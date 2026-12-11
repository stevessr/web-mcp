package runtime

import (
 "bufio"
 "context"
 "crypto/rand"
 "encoding/base64"
 "encoding/hex"
 "errors"
 "fmt"
 "io"
 "os"
 "os/exec"
 "strconv"
 "strings"
 "sync"
 "time"
)

const sessionIdle = 2*time.Minute

// Only one approved shell process is retained per service. Its state is memory
// only, and it is never automatically recreated by replaying previous commands.
type shellSession struct {
 shell string
 cmd *exec.Cmd
 input io.WriteCloser
 output *os.File
 reader *bufio.Reader
 done chan struct{}
}

func startSession(dir,shell string)(*shellSession,error){
 binary,err:=exec.LookPath(shell);if err!=nil{return nil,err}
 var args []string
 switch shell{
 case "sh": args=[]string{"-s"}
 case "bash":args=[]string{"--noprofile","--norc","-s"}
 case "fish":
  // A noninteractive Fish script read from stdin may wait for EOF. Start
  // an explicit record reader instead, with command stdin kept separate.
  args=[]string{"--no-config","-c",`while builtin read --null --local __wm_source
    eval "$__wm_source" </dev/null
end`}
 case "pwsh":
  // Read complete frames ourselves. The console's stdin parser may wait
  // for more input after a compound statement while the pipe stays open.
  args=[]string{"-NoLogo","-NoProfile","-NonInteractive","-Command",`[Console]::OutputEncoding = [Text.Encoding]::UTF8
while ($null -ne ($__wm_frame = [Console]::ReadLine())) {
    . ([scriptblock]::Create($__wm_frame))
}`}
 default:return nil,errors.New("unsupported shell")
 }
 cmd:=exec.Command(binary,args...)
 cmd.Dir=dir
 cmd.Env=cleanEnvironment()
 in,err:=cmd.StdinPipe();if err!=nil{return nil,err}
 rd,wr,err:=os.Pipe();if err!=nil{in.Close();return nil,err}
 cmd.Stdout=wr
 cmd.Stderr=wr
 if err=cmd.Start();err!=nil{in.Close();rd.Close();wr.Close();return nil,err}
 wr.Close()
 s:=&shellSession{shell:shell,cmd:cmd,input:in,output:rd,reader:bufio.NewReaderSize(rd,8192),done:make(chan struct{})}
 go func(){_ = cmd.Wait();close(s.done)}()
 return s,nil
}

func(s *shellSession) close(){
 _ = s.cmd.Process.Kill()
 _ = s.input.Close()
 _ = s.output.Close()
 <-s.done
}

func(s *shellSession) exited()bool{
 select{case <-s.done:return true;default:return false}
}

func shellQuote(v string)string{return "'"+strings.ReplaceAll(v,"'","'\\''")+"'"}
func fishQuote(v string)string{return "'"+strings.NewReplacer("\\","\\\\","'","\\'").Replace(v)+"'"}

func sessionLine(shell,source,marker string)string{
 switch shell{
 case "fish":
  return "eval "+fishQuote(source)+"; set -l __wm_status $status; printf '\\n"+marker+"%s\\n' $__wm_status\n"
 case "pwsh":
  encoded:=base64.StdEncoding.EncodeToString([]byte(source))
  return "$global:LASTEXITCODE = 0; try { . ([scriptblock]::Create([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('"+encoded+"')))); if ($?) { $__wm_status = $LASTEXITCODE } else { $__wm_status = 1 } } catch { Write-Output $_; $__wm_status = 1 }; [Console]::WriteLine(\"\x60n"+marker+"$__wm_status\")\n"
 default:
  return "eval "+shellQuote(source)+"; __wm_status=$?; printf '\\n"+marker+"%s\\n' \"$__wm_status\"\n"
 }
}

func(s *shellSession) run(ctx context.Context,source string)(Result,error){
 if strings.IndexByte(source, 0) >= 0 {return Result{},errors.New("shell command contains NUL")}
 var raw [16]byte
 if _,err:=rand.Read(raw[:]);err!=nil{return Result{},err}
 marker:="__WEB_MCP_"+hex.EncodeToString(raw[:])+"_"
 type outcome struct{result Result;err error}
 done:=make(chan outcome,1)
 go func(){
  frame:=sessionLine(s.shell,source,marker)
  if s.shell=="fish" {frame+="\x00"}
  if _,err:=io.WriteString(s.input,frame);err!=nil{done<-outcome{err:err};return}
  var out capped
  for{
   line,err:=s.reader.ReadSlice('\n')
   if err==nil{
    plain:=strings.TrimRight(string(line),"\r\n")
    if strings.HasPrefix(plain,marker){
     code,e:=strconv.Atoi(strings.TrimPrefix(plain,marker))
     if e!=nil{done<-outcome{err:errors.New("invalid shell completion marker")};return}
     result:=Result{Output:strings.TrimSuffix(strings.TrimSuffix(out.buf.String(),"\n"),"\r"),ExitCode:code,Truncated:out.truncated}
     done<-outcome{result:result};return
    }
   }
   if len(line)>0{_,_ = out.Write(line)}
   if err!=nil && !errors.Is(err,bufio.ErrBufferFull){done<-outcome{err:fmt.Errorf("shell ended before completion: %w",err)};return}
  }
 }()
 select{
 case v:=<-done:return v.result,v.err
 case <-ctx.Done():
  _ = s.cmd.Process.Kill()
  _ = s.input.Close()
  _ = s.output.Close()
  <-done
  return Result{},ctx.Err()
 }
}

type sessions struct{
 mu sync.Mutex
 current *shellSession
 timer *time.Timer
 closed bool
 generation uint64
 idle time.Duration
 expires time.Time
}

func(p *sessions) resetLocked(){
 p.generation++
 p.expires=time.Time{}
 if p.timer!=nil{p.timer.Stop();p.timer=nil}
 if p.current!=nil{p.current.close();p.current=nil}
}

func(p *sessions) close(){
 p.mu.Lock();defer p.mu.Unlock()
 p.closed=true
 p.resetLocked()
}

func(p *sessions) run(ctx context.Context,dir,shell,source string)(Result,error){
 p.mu.Lock();defer p.mu.Unlock()
 if p.closed{return Result{},errors.New("shell manager closed")}
 p.generation++
 if p.timer!=nil{p.timer.Stop();p.timer=nil}
 if p.current!=nil&&(p.current.shell!=shell||p.current.exited()){p.resetLocked()}
 if p.current==nil{
  s,err:=startSession(dir,shell);if err!=nil{return Result{},err};p.current=s
 }
 out,err:=p.current.run(ctx,source)
 if err!=nil{p.resetLocked();return out,err}
 gen:=p.generation
 idle:=p.idle
 if idle<=0{idle=sessionIdle}
 p.expires=time.Now().Add(idle)
 p.timer=time.AfterFunc(idle,func(){
  p.mu.Lock();defer p.mu.Unlock()
  if p.generation==gen{p.resetLocked()}
 })
 return out,nil
}

func(p *sessions) reset()bool{
 if !p.mu.TryLock(){return false}
 defer p.mu.Unlock()
 if p.closed{return false}
 p.resetLocked()
 return true
}

func(p *sessions) status()string{
 // Polling must never block the desktop thread while a command is running.
 if !p.mu.TryLock(){return "Retained shell busy"}
 defer p.mu.Unlock()
 if p.closed{return "Retained shell closed"}
 if p.current==nil||p.current.exited(){return "No retained shell"}
 left:=time.Until(p.expires).Round(time.Second)
 if left<0{left=0}
 return fmt.Sprintf("Retained %s shell; idle expiry in %s",p.current.shell,left)
}
