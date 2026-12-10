package runtime

import(
 "context"
 "os"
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
