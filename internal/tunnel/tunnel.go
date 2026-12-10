package tunnel

import(
 "bufio"
 "context"
 "errors"
 "net/url"
 "os/exec"
 "regexp"
 "strings"
 "sync"
)

var quickURL=regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com\b`)

type Tunnel struct{
 mu sync.Mutex
 address string
 state string
 cancel context.CancelFunc
 done chan struct{}
}

func Start(publicURL,config,name string)(*Tunnel,error){
 ctx,cancel:=context.WithCancel(context.Background())
 var args []string
 publicURL=strings.TrimSpace(publicURL)
 if publicURL==""{
  args=[]string{"tunnel","--no-autoupdate","--url","http://127.0.0.1:8765","--http-host-header","127.0.0.1:8765"}
 }else{
  u,err:=url.Parse(publicURL)
  if err!=nil||u.Scheme!="https"||u.Hostname()==""||u.User!=nil||u.RawQuery!=""||u.Fragment!=""||(u.Path!=""&&u.Path!="/"){
   cancel();return nil,errors.New("custom public address must be an HTTPS origin")
  }
  if config==""||name==""{cancel();return nil,errors.New("named tunnel needs local config path and tunnel name")}
  args=[]string{"tunnel","--no-autoupdate","--config",config,"run",name}
 }
 cmd:=exec.CommandContext(ctx,"cloudflared",args...)
 stderr,err:=cmd.StderrPipe();if err!=nil{cancel();return nil,err}
 if err=cmd.Start();err!=nil{cancel();return nil,err}
 t:=&Tunnel{cancel:cancel,done:make(chan struct{}),state:"Starting"}
 go func(){
  defer close(t.done)
  scanner:=bufio.NewScanner(stderr)
  scanner.Buffer(make([]byte,4096),1<<20)
  for scanner.Scan(){
   line:=scanner.Text()
   t.mu.Lock()
   if publicURL==""{
    if found:=quickURL.FindString(line);found!=""{t.address=found+"/mcp";t.state="URL assigned"}
   }else if strings.Contains(line,"Registered tunnel connection"){
    t.address=strings.TrimRight(publicURL,"/")+"/mcp";t.state="Connected (verify configured route)"
   }
   t.mu.Unlock()
  }
  if scanner.Err()!=nil {cancel()}
  err:=cmd.Wait()
  t.mu.Lock();defer t.mu.Unlock()
  t.address=""
  if err!=nil&&ctx.Err()==nil{t.state="Exited: "+err.Error()}else{t.state="Stopped"}
 }()
 return t,nil
}
func(t *Tunnel) Status()(string,string){t.mu.Lock();defer t.mu.Unlock();return t.address,t.state}
func(t *Tunnel) Stop(){t.cancel();<-t.done}

func(t *Tunnel) Running()bool{select{case <-t.done:return false;default:return true}}
