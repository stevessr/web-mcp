package server

import (
 "bytes"
 "context"
 "encoding/json"
 "io"
 "net/http"
 "os"
 "path/filepath"
 "testing"
 "time"

 "github.com/stevessr/web-mcp/internal/runtime"
)

// Exercise the real HTTP server and JSON-RPC transport rather than a mock handler.
func TestMCPHTTP(t *testing.T) {
 dir:=t.TempDir()
 if err:=os.WriteFile(filepath.Join(dir,"sample.txt"),[]byte("sample"),0600);err!=nil{t.Fatal(err)}
 s,err:=start(dir,"127.0.0.1:0")
 if err!=nil{t.Fatal(err)}
 defer s.Stop()
 client:=&http.Client{Timeout:8*time.Second}
 type reply struct{
  Result json.RawMessage `json:"result"`
  Error json.RawMessage `json:"error"`
 }
 call:=func(ctx context.Context,body string,token string)(int,reply,error){
  req,err:=http.NewRequestWithContext(ctx,http.MethodPost,s.URL,bytes.NewBufferString(body))
  if err!=nil{return 0,reply{},err}
  req.Header.Set("Authorization","Bearer "+token)
  req.Header.Set("Content-Type","application/json")
  req.Header.Set("Accept","application/json, text/event-stream")
  req.Header.Set("MCP-Protocol-Version","2025-11-25")
  res,err:=client.Do(req);if err!=nil{return 0,reply{},err};defer res.Body.Close()
  b,err:=io.ReadAll(res.Body);if err!=nil{return res.StatusCode,reply{},err}
  if res.StatusCode!=200{return res.StatusCode,reply{},nil}
  var out reply
  err=json.Unmarshal(b,&out)
  return res.StatusCode,out,err
 }
 ctx:=context.Background()
 initialize:=`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"integration","version":"1"}}}`
 if status,_,err:=call(ctx,initialize,"invalid");err!=nil||status!=401{t.Fatalf("unauthenticated: %d %v",status,err)}
 if status,r,err:=call(ctx,initialize,s.Token);err!=nil||status!=200||len(r.Error)!=0||len(r.Result)==0{t.Fatalf("initialize: %d %+v %v",status,r,err)}
 if status,_,err:=call(ctx,`{"jsonrpc":"2.0","method":"notifications/initialized"}`,s.Token);err!=nil||status!=202{t.Fatalf("initialized notification: %d %v",status,err)}
 status,r,err:=call(ctx,`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,s.Token)
 if err!=nil||status!=200||len(r.Error)!=0{t.Fatalf("tools/list: %d %+v %v",status,r,err)}
 var list struct{Tools []struct{Name string `json:"name"`} `json:"tools"`}
 if err=json.Unmarshal(r.Result,&list);err!=nil{t.Fatal(err)}
 names:=map[string]bool{}
 for _,tool:=range list.Tools{names[tool.Name]=true}
 for _,name:=range []string{"sh","exec","read","write","node"}{if !names[name]{t.Errorf("missing tool %s",name)}}

 // A real read request must wait until the local gate is decided.
 type outcome struct{status int;r reply;err error}
 done:=make(chan outcome,1)
 go func(){
  status,r,err:=call(ctx,`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read","arguments":{"path":"sample.txt"}}}`,s.Token)
  done<-outcome{status,r,err}
 }()
 deadline:=time.Now().Add(4*time.Second)
 for {
  if review,ok:=s.Engine.Gate.PendingReview();ok{
   if review.Advice!=runtime.AdviceReadDisclosure{t.Fatalf("missing local read advice: %+v",review)}
   if !s.Engine.Gate.Decide(review.ID,true){t.Fatal("approval rejected")}
   break
  }
  select{case out:=<-done:t.Fatalf("completed before approval: %+v",out);default:}
  if time.Now().After(deadline){t.Fatal("request never reached gate")}
  time.Sleep(10*time.Millisecond)
 }
 out:=<-done
 if out.err!=nil||out.status!=200||len(out.r.Error)!=0||!bytes.Contains(out.r.Result,[]byte("sample")){t.Fatalf("read: %+v",out)}
}
