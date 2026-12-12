package runtime

import (
 "bytes"
 "context"
 "crypto/rand"
 "encoding/hex"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "os"
 "os/exec"
 "path/filepath"
 "strings"
 "sync"
 "time"

 "github.com/MoeForge/moejs"
 "github.com/stevessr/web-mcp/internal/settings"
)

const MaxInput = 4096
const MaxOutput = 65536

type Request struct {
 ID string
 Detail string
 Tool string
 advice Advice
 answer chan bool
 approval context.Context
 decided bool
}

type Gate struct {
 mu sync.Mutex
 pending *Request
 history []AuditEvent
}

// Snapshot preserves the original status API for callers that do not display a countdown.
func (g *Gate) Snapshot() (string, string) {
 id, detail, _ := g.SnapshotWithDeadline()
 return id, detail
}

// SnapshotWithDeadline reads the displayed request and its effective approval
// deadline together. A disconnected or expired request is no longer visible,
// even if its handler has not finished cleaning up.
func (g *Gate) SnapshotWithDeadline() (string, string, time.Time) {
 g.mu.Lock()
 defer g.mu.Unlock()
 if g.pending == nil { return "", "No pending request", time.Time{} }
 if g.pending.decided { return "", "Request decided; waiting for completion", time.Time{} }
 if !g.pending.awaitingDecision() { return "", "No pending request", time.Time{} }
 deadline, _ := g.pending.approval.Deadline()
 return g.pending.ID, g.pending.Detail, deadline
}

func (r *Request) awaitingDecision() bool {
 return r != nil && !r.decided && approvalError(r.approval) == nil
}

// Reject at the deadline even if the context timer has not been scheduled yet.
func approvalError(ctx context.Context) error {
 if err := ctx.Err(); err != nil { return err }
 if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) { return context.DeadlineExceeded }
 return nil
}

// PendingReview returns a single immutable snapshot for the local approval UI.
func (g *Gate) PendingReview() (Review, bool) {
 g.mu.Lock()
 defer g.mu.Unlock()
 if !g.pending.awaitingDecision() { return Review{}, false }
 return Review{ID:g.pending.ID, Detail:g.pending.Detail, Advice:g.pending.advice}, true
}

func (g *Gate) Decide(id string, allow bool) bool {
 g.mu.Lock()
 defer g.mu.Unlock()
 if id == "" || !g.pending.awaitingDecision() || g.pending.ID != id { return false }
 select { case g.pending.answer <- allow: g.pending.decided=true; state:="denied";if allow{state="approved"};g.recordLocked(id,g.pending.Tool,state,0);return true; default: return false }
}

func (g *Gate) Approve(ctx context.Context, name string, args any, action func(context.Context) (Result,error)) (Result,error) {
 b, err := json.MarshalIndent(args, "", "  ")
 if err != nil { return Result{},err }
 if len(b) > MaxInput { return Result{},errors.New("request exceeds approval display limit") }
 var id [16]byte
 if _,err = rand.Read(id[:]);err != nil { return Result{},err }
 approval,cancel := context.WithTimeout(ctx,45*time.Second)
 defer cancel()
 p := &Request{approval:approval,ID:hex.EncodeToString(id[:]),Detail:name+"\n"+string(b),Tool:name,advice:classifyRequest(name,args),answer:make(chan bool,1)}
 g.mu.Lock()
 if err:=approvalError(approval);err!=nil{g.mu.Unlock();return Result{},err}
 if g.pending != nil { g.mu.Unlock(); return Result{},errors.New("another request is pending or running") }
 g.pending=p
 g.recordLocked(p.ID,name,"pending",0)
 g.mu.Unlock()
 approvalCancelled := false
 defer func(){
  g.mu.Lock()
  defer g.mu.Unlock()
  if approvalCancelled { g.recordLocked(p.ID,name,"approval expired or cancelled",0) }
  g.pending=nil
 }()
 select {
 case <-approval.Done(): approvalCancelled=true;return Result{},approval.Err()
 case allowed:= <-p.answer:
  if !allowed {return Result{},errors.New("local operator denied request")}
 }
 if err:=approvalError(approval);err!=nil{g.record(p.ID,name,"cancelled before execution",0);return Result{},err}
 run,stop:=context.WithTimeout(ctx,30*time.Second)
 defer stop()
 started:=time.Now()
 g.record(p.ID,name,"running",0)
 result,err:=action(run)
 state:="completed"
 if run.Err()!=nil{state="execution timeout or cancelled"}else if err!=nil{state="failed"}else if result.ExitCode!=0{state="nonzero exit"}
 g.record(p.ID,name,state,time.Since(started))
 return result,err
}

type Result struct {
 Output string `json:"output"`
 Stderr string `json:"stderr,omitempty"`
 ExitCode int `json:"exitCode"`
 Truncated bool `json:"truncated,omitempty"`
}
type ShellArgs struct {
 Command string `json:"command" jsonschema:"Shell source; local confirmation required"`
 Shell string `json:"shell,omitempty" jsonschema:"pwsh, bash, fish, or sh"`
 Persistent *bool `json:"persistent,omitempty" jsonschema:"Use retained shell when locally enabled; false always requests a fresh process"`
}
type ExecArgs struct {
 Program string `json:"program" jsonschema:"Executable name from the locally installed PATH"`
 Args []string `json:"args,omitempty"`
}
type ReadArgs struct { Path string `json:"path"` }
type WriteArgs struct {
 Path string `json:"path"`
 Content string `json:"content"`
}
type NodeArgs struct {
 Code string `json:"code"`
 Runtime string `json:"runtime,omitempty" jsonschema:"node, bun, or moejs; default moejs"`
}

type Engine struct {
 Root *os.Root
 Dir string
 Gate Gate
 options settings.Settings
 sessions sessions
}

func Open(dir string) (*Engine,error) {return OpenWithSettings(dir,settings.Default())}

func OpenWithSettings(dir string,options settings.Settings) (*Engine,error) {
 if err:=options.Validate();err!=nil{return nil,err}
 absolute,err:=filepath.Abs(dir)
 if err!=nil{return nil,err}
 root,err:=os.OpenRoot(absolute)
 if err!=nil{return nil,err}
 return &Engine{Root:root,Dir:absolute,options:options,sessions:sessions{idle:options.IdleTimeout()}},nil
}

func (e *Engine) Shell(ctx context.Context,a ShellArgs)(Result,error){
 if a.Shell=="" {a.Shell=e.options.Shell}
 persistent:=e.options.Persistent
 if a.Persistent!=nil{persistent=*a.Persistent}
 if persistent&&!e.options.Persistent{return Result{},errors.New("persistent shell is not enabled by the local operator")}
 a.Persistent=&persistent
 var args []string
 switch a.Shell {
 case "pwsh":args=[]string{"-NoLogo","-NoProfile","-NonInteractive","-Command",a.Command}
 case "bash","fish","sh":args=[]string{"-c",a.Command}
 default:return Result{},errors.New("unsupported shell")
 }
 return e.Gate.Approve(ctx,"sh",a,func(ctx context.Context)(Result,error){
  if persistent{return e.sessions.run(ctx,e.Dir,a.Shell,a.Command)}
  return e.run(ctx,a.Shell,args)
 })
}

func(e *Engine) ShellStatus()string{return e.sessions.status()}

func(e *Engine) ResetShell()bool{return e.sessions.reset()}

func(e *Engine) Close()error{e.sessions.close();return e.Root.Close()}

func (e *Engine) Exec(ctx context.Context,a ExecArgs)(Result,error){
 if a.Program=="" || strings.ContainsAny(a.Program,"/\\:") {return Result{},errors.New("use a program name on the local PATH")}
 return e.Gate.Approve(ctx,"exec",a,func(ctx context.Context)(Result,error){return e.run(ctx,a.Program,a.Args)})
}

func (e *Engine) Read(ctx context.Context,a ReadArgs)(Result,error){
 if !filepath.IsLocal(a.Path){return Result{},errors.New("path must be workspace-relative")}
 return e.Gate.Approve(ctx,"read",a,func(ctx context.Context)(Result,error){
  f,err:=e.Root.Open(a.Path);if err!=nil{return Result{},err};defer f.Close()
  info,err:=f.Stat();if err!=nil{return Result{},err}
  if !info.Mode().IsRegular(){return Result{},errors.New("not a regular file")}
  b,err:=io.ReadAll(io.LimitReader(f,MaxOutput+1));if err!=nil{return Result{},err}
  truncated:=len(b)>MaxOutput;if truncated{b=b[:MaxOutput]}
  return Result{Output:string(b),Truncated:truncated},nil
 })
}

func (e *Engine) Write(ctx context.Context,a WriteArgs)(Result,error){
 if !filepath.IsLocal(a.Path){return Result{},errors.New("path must be workspace-relative")}
 return e.Gate.Approve(ctx,"write",a,func(ctx context.Context)(Result,error){
  // Exclusive creation prevents accidental overwrite and symlink replacement.
  f,err:=e.Root.OpenFile(a.Path,os.O_WRONLY|os.O_CREATE|os.O_EXCL,0600)
  if err!=nil{return Result{},err}
  n,err:=io.WriteString(f,a.Content)
  closeErr:=f.Close()
  if err!=nil{return Result{},err};if closeErr!=nil{return Result{},closeErr}
  return Result{Output:fmt.Sprintf("created %d bytes",n)},nil
 })
}

func (e *Engine) Node(ctx context.Context,a NodeArgs)(Result,error){
 if a.Runtime==""{a.Runtime="moejs"}
 switch a.Runtime{case "node","bun","moejs":default:return Result{},errors.New("unsupported JS runtime")}
 return e.Gate.Approve(ctx,"node",a,func(ctx context.Context)(Result,error){
  if a.Runtime!="moejs"{return e.run(ctx,a.Runtime,[]string{"-e",a.Code})}
  rt:=moejs.NewRuntime(moejs.Options{MemoryLimit:32<<20,DisableDynamicCode:true})
  script,err:=moejs.CompileScript("agent.js",a.Code);if err!=nil{return Result{},err}
  var out []byte
  err=rt.RunContext(ctx,func(rt *moejs.Runtime)error{
   v,err:=rt.RunScript(script);if err!=nil{return err}
   out,err=rt.AppendJSON(nil,v)
   return err
  })
  if err!=nil{return Result{},err}
  if len(out)>MaxOutput{return Result{Output:string(out[:MaxOutput]),Truncated:true},nil}
  return Result{Output:string(out)},nil
 })
}

type capped struct{buf bytes.Buffer;truncated bool}
func (c *capped) Write(p []byte)(int,error){
 n:=len(p);keep:=MaxOutput-c.buf.Len()
 if keep<n{c.truncated=true;p=p[:keep]}
 _,_ = c.buf.Write(p)
 return n,nil
}

func (e *Engine) run(ctx context.Context,program string,args []string)(Result,error){
 binary,err:=exec.LookPath(program);if err!=nil{return Result{},err}
 cmd:=exec.CommandContext(ctx,binary,args...)
 cmd.Dir=e.Dir
 cmd.WaitDelay=2*time.Second
 cmd.Env=cleanEnvironment()
 var stdout,stderr capped
 cmd.Stdout=&stdout;cmd.Stderr=&stderr
 err=cmd.Run()
 result:=Result{Output:stdout.buf.String(),Stderr:stderr.buf.String(),Truncated:stdout.truncated||stderr.truncated}
 if cmd.ProcessState!=nil{result.ExitCode=cmd.ProcessState.ExitCode()}
 if ctx.Err()!=nil{return result,ctx.Err()}
 var exit *exec.ExitError
 if err!=nil && !errors.As(err,&exit){return result,err}
 return result,nil
}

func cleanEnvironment()[]string{
 env:=[]string{}
 for _,name:=range []string{"PATH","SystemRoot","WINDIR","TEMP","TMP","TMPDIR","LANG","LC_ALL"}{
  if value,ok:=os.LookupEnv(name);ok{env=append(env,name+"="+value)}
 }
 return env
}
