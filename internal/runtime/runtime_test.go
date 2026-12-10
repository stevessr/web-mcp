package runtime

import(
 "context"
 "os"
 "os/exec"
 "github.com/stevessr/web-mcp/internal/settings"
 "path/filepath"
 "testing"
 "time"
)

func TestGateDenial(t *testing.T){
 var g Gate
 called:=false
 done:=make(chan error,1)
 go func(){_,err:=g.Approve(context.Background(),"test",struct{}{},func(context.Context)(Result,error){called=true;return Result{},nil});done<-err}()
 deadline:=time.Now().Add(time.Second)
 for{
  id,_:=g.Snapshot()
  if id!=""{if g.Decide("wrong",true){t.Fatal("stale id accepted")};g.Decide(id,false);break}
  if time.Now().After(deadline){t.Fatal("no pending request")}
  time.Sleep(time.Millisecond)
 }
 if err:=<-done;err==nil||called{t.Fatal("denied action ran")}
}

func TestPathTraversal(t *testing.T){
 e,err:=Open(t.TempDir());if err!=nil{t.Fatal(err)};defer e.Root.Close()
 if _,err=e.Read(context.Background(),ReadArgs{Path:"../outside"});err==nil{t.Fatal("traversal accepted")}
 if _,err=e.Write(context.Background(),WriteArgs{Path:filepath.Join(os.TempDir(),"x")});err==nil{t.Fatal("absolute path accepted")}
}

func TestGateCancellationAndSingleDecision(t *testing.T){
 var g Gate
 ctx,cancel:=context.WithCancel(context.Background())
 defer cancel()
 done:=make(chan error,1)
 go func(){_,err:=g.Approve(ctx,"test",struct{}{},func(context.Context)(Result,error){return Result{},nil});done<-err}()
 deadline:=time.Now().Add(time.Second)
 for {
  id,_:=g.Snapshot()
  if id!=""{
   if !g.Decide(id,false){t.Fatal("first decision rejected")}
   if g.Decide(id,true){t.Fatal("second decision accepted")}
   break
  }
  if time.Now().After(deadline){t.Fatal("no request")}
  time.Sleep(time.Millisecond)
 }
 if err:=<-done;err==nil{t.Fatal("denial accepted")}
 ctx2,cancel2:=context.WithCancel(context.Background())
 cancel2()
 _,err:=g.Approve(ctx2,"cancelled",struct{}{},func(context.Context)(Result,error){t.Error("cancelled action ran");return Result{},nil})
 if err==nil{t.Fatal("expected cancellation")}
 if id,_:=g.Snapshot();id!=""{t.Fatal("gate not released")}
}

func approved(t *testing.T,e *Engine,fn func(context.Context)(Result,error))(Result,error){
 t.Helper()
 ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second)
 defer cancel()
 type outcome struct{result Result;err error}
 done:=make(chan outcome,1)
 go func(){result,err:=fn(ctx);done<-outcome{result,err}}()
 for {
  id,_:=e.Gate.Snapshot()
  if id!=""{
   if !e.Gate.Decide(id,true){t.Fatal("approval failed")}
   select{case out:=<-done:return out.result,out.err;case <-ctx.Done():t.Fatal("operation timed out")}
  }
  select{
  case out:=<-done:return out.result,out.err
  case <-ctx.Done():t.Fatal("approval timed out")
  case <-time.After(time.Millisecond):
  }
 }
}

func TestApprovedFileOperations(t *testing.T){
 e,err:=Open(t.TempDir());if err!=nil{t.Fatal(err)}
 defer e.Root.Close()
 _,err=approved(t,e,func(ctx context.Context)(Result,error){return e.Write(ctx,WriteArgs{Path:"hello.txt",Content:"hello"})})
 if err!=nil{t.Fatal(err)}
 out,err:=approved(t,e,func(ctx context.Context)(Result,error){return e.Read(ctx,ReadArgs{Path:"hello.txt"})})
 if err!=nil||out.Output!="hello"{t.Fatalf("read: %+v %v",out,err)}
 _,err=approved(t,e,func(ctx context.Context)(Result,error){return e.Write(ctx,WriteArgs{Path:"hello.txt",Content:"changed"})})
 if err==nil{t.Fatal("existing file overwritten")}
 data,err:=os.ReadFile(filepath.Join(e.Dir,"hello.txt"))
 if err!=nil||string(data)!="hello"{t.Fatalf("file changed: %q %v",data,err)}
}

func TestEmbeddedJS(t *testing.T){
 e,err:=Open(t.TempDir());if err!=nil{t.Fatal(err)}
 defer e.Root.Close()
 out,err:=approved(t,e,func(ctx context.Context)(Result,error){return e.Node(ctx,NodeArgs{Code:"21 * 2",Runtime:"moejs"})})
 if err!=nil||out.Output!="42"{t.Fatalf("JS: %+v %v",out,err)}
}

func TestOutputLimit(t *testing.T){
 var output capped
 p:=make([]byte,MaxOutput+10)
 n,err:=output.Write(p)
 if n!=len(p)||err!=nil||output.buf.Len()!=MaxOutput||!output.truncated{t.Fatal("output limit not enforced")}
}

func TestPersistentShell(t *testing.T){
 if _,err:=exec.LookPath("sh");err!=nil{t.Skip("sh unavailable")}
 e,err:=OpenWithSettings(t.TempDir(),settings.Settings{Shell:"sh",Persistent:true});if err!=nil{t.Fatal(err)}
 defer e.Close()
 run:=func(command string,persistent *bool)(Result,error){
  return approved(t,e,func(ctx context.Context)(Result,error){return e.Shell(ctx,ShellArgs{Command:command,Persistent:persistent})})
 }
 if out,err:=run("WM_TEST=hello",nil);err!=nil||out.ExitCode!=0{t.Fatalf("assign: %+v %v",out,err)}
 if out,err:=run("printf '%s' \"$WM_TEST\"",nil);err!=nil||out.Output!="hello"{t.Fatalf("retain: %+v %v",out,err)}
 fresh:=false
 if out,err:=run("printf '%s' \"$WM_TEST\"", &fresh);err!=nil||out.Output!=""{t.Fatalf("fresh: %+v %v",out,err)}
 if !e.ResetShell(){t.Fatal("reset failed")}
 if out,err:=run("printf '%s' \"$WM_TEST\"",nil);err!=nil||out.Output!=""{t.Fatalf("reset: %+v %v",out,err)}
}

func TestPersistentDisabled(t *testing.T){
 e,err:=Open(t.TempDir());if err!=nil{t.Fatal(err)};defer e.Close()
 yes:=true
 if _,err=e.Shell(context.Background(),ShellArgs{Command:"ignored",Persistent:&yes});err==nil{t.Fatal("persistent shell accepted without local opt-in")}
}
