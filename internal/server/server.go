package server

import (
 "context"
 "crypto/rand"
 "crypto/subtle"
 "encoding/hex"
 "fmt"
 "net"
 "net/http"
 "sync"
 "time"

 "github.com/modelcontextprotocol/go-sdk/mcp"
 agent "github.com/stevessr/web-mcp/internal/runtime"
 "github.com/stevessr/web-mcp/internal/settings"
)

type Server struct {
 Engine *agent.Engine
 Token string
 URL string
 http *http.Server
 cancel context.CancelFunc
 done chan struct{}
 stopOnce sync.Once
}

// Tool calls here use one authenticated JSON-response POST, including for
// older protocol versions whose SDK handler context outlives that POST.
type postContextKey struct{}

func register[A any](s *mcp.Server,name,description string,run func(context.Context,A)(agent.Result,error)){
 mcp.AddTool(s,&mcp.Tool{Name:name,Description:description},func(ctx context.Context,_ *mcp.CallToolRequest,a A)(*mcp.CallToolResult,agent.Result,error){
  if post, ok := ctx.Value(postContextKey{}).(context.Context); ok {
   bound,cancel:=context.WithCancel(ctx)
   defer cancel()
   stop:=context.AfterFunc(post,cancel)
   defer stop()
   if post.Err()!=nil { cancel() }
   ctx=bound
  }
  out,err:=run(ctx,a)
  return nil,out,err
 })
}

func auth(token string,next http.Handler)http.Handler{
 return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  if r.URL.Path!="/mcp"{http.NotFound(w,r);return}
  if r.Header.Get("Origin")!=""{http.Error(w,"browser origins not supported",http.StatusForbidden);return}
  if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")),[]byte("Bearer "+token))!=1{
   w.Header().Set("WWW-Authenticate","Bearer")
   http.Error(w,"unauthorized",http.StatusUnauthorized);return
  }
  if r.Method!=http.MethodPost{w.Header().Set("Allow","POST");http.Error(w,"JSON response mode",http.StatusMethodNotAllowed);return}
  r.Body=http.MaxBytesReader(w,r.Body,32<<10)
  next.ServeHTTP(w,r.WithContext(context.WithValue(r.Context(),postContextKey{},r.Context())))
 })
}

func Start(dir string)(*Server,error){return start(dir,"127.0.0.1:8765")}

func StartWithSettings(dir string,options settings.Settings)(*Server,error){return startWithSettings(dir,"127.0.0.1:8765",options)}

func start(dir,listen string)(*Server,error){return startWithSettings(dir,listen,settings.Default())}

func startWithSettings(dir,listen string,options settings.Settings)(*Server,error){
 e,err:=agent.OpenWithSettings(dir,options);if err!=nil{return nil,err}
 ln,err:=net.Listen("tcp",listen)
 if err!=nil{e.Close();return nil,err}
 var raw [32]byte
 if _,err=rand.Read(raw[:]);err!=nil{ln.Close();e.Close();return nil,err}
 token:=hex.EncodeToString(raw[:])
 m:=mcp.NewServer(&mcp.Implementation{Name:"web-mcp",Version:"0.1.0"},nil)
 register(m,"sh","Run shell source after local operator approval",e.Shell)
 register(m,"exec","Execute an installed program with separate arguments after local approval",e.Exec)
 register(m,"read","Read a workspace-relative regular file after local approval",e.Read)
 register(m,"write","Create a new workspace-relative file after local approval",e.Write)
 register(m,"node","Evaluate JavaScript with a client-selected runtime after local approval",e.Node)
 handler:=mcp.NewStreamableHTTPHandler(func(*http.Request)*mcp.Server{return m},&mcp.StreamableHTTPOptions{Stateless:true,JSONResponse:true})
 ctx,cancel:=context.WithCancel(context.Background())
 h:=&http.Server{Handler:auth(token,handler),ReadHeaderTimeout:5*time.Second,ReadTimeout:10*time.Second,WriteTimeout:90*time.Second,IdleTimeout:30*time.Second,MaxHeaderBytes:8192,BaseContext:func(net.Listener)context.Context{return ctx}}
 s:=&Server{Engine:e,Token:token,URL:fmt.Sprintf("http://%s/mcp",ln.Addr()),http:h,cancel:cancel,done:make(chan struct{})}
 go func(){defer close(s.done);_ = h.Serve(ln)}()
 return s,nil
}

func(s *Server) Stop(){s.stopOnce.Do(func(){
 s.cancel()
 ctx,cancel:=context.WithTimeout(context.Background(),3*time.Second);defer cancel()
 if s.http.Shutdown(ctx)!=nil{_ = s.http.Close()}
 <-s.done
 _ = s.Engine.Close()
 })
}
