package main

import(
 "log"
 "os"

 "github.com/egoist/mygo"
 s "github.com/egoist/mygo/style"
 "github.com/egoist/mygo/ui"
 "github.com/stevessr/web-mcp/internal/server"
 "github.com/stevessr/web-mcp/internal/tunnel"
)

func main(){
 var srv *server.Server
 var tun *tunnel.Tunnel
 stop:=func(){if tun!=nil{tun.Stop();tun=nil};if srv!=nil{srv.Stop();srv=nil}}
 defer stop()
 mygo.App.WhenReady(func(){
  mygo.NewWindow(mygo.WindowOptions{Title:"Web-MCP",Content:ui.View(func(){
   dir:=ui.NewSignal("")
   domain:=ui.NewSignal("")
   config:=ui.NewSignal("")
   name:=ui.NewSignal("")
   status:=ui.NewSignal("Stopped — no network access")
   address:=ui.NewSignal("")
   token:=ui.NewSignal("")
   request:=ui.NewSignal("No pending request")
   var shown string
   refresh:=func(){
    if srv==nil{return}
    id,detail:=srv.Engine.Gate.Snapshot()
    shown=id
    request.Set(detail)
    if tun!=nil{a,state:=tun.Status();if a==""{address.Set(srv.URL)}else{address.Set(a)};status.Set(state);if !tun.Running(){tun=nil}}
   }
   ui.ScrollView().Style(s.Width(s.Fill),s.Height(s.Fill),s.Gap(8),s.Padding(16)).Children(func(){
    ui.Text("Web-MCP / Local operator console").Style(s.FontSize(22))
    ui.Text("Choose a dedicated workspace. Every tool call requires local approval.")
    ui.TextInput(dir).Placeholder("Absolute workspace directory")
    ui.PrimaryButton("Start local MCP").OnClick(func(){
     if srv!=nil{return}
     if dir.Peek()==""{status.Set("Choose a workspace first");return}
     var err error
     srv,err=server.Start(dir.Peek());if err!=nil{status.Set(err.Error());return}
     status.Set("Local server running");address.Set(srv.URL);token.Set(srv.Token)
    })
    ui.Text("Cloudflare Tunnel — optional; blank domain = temporary")
    ui.TextInput(domain).Placeholder("https://mcp.example.com (optional)")
    ui.TextInput(config).Placeholder("Named tunnel config path")
    ui.TextInput(name).Placeholder("Named tunnel name or UUID")
    ui.Button("Start tunnel").OnClick(func(){
     if srv==nil{return}
     if tun!=nil{if tun.Running(){return};tun=nil}
     var err error
     tun,err=tunnel.Start(domain.Peek(),config.Peek(),name.Peek());if err!=nil{status.Set(err.Error());return}
     refresh()
    })
    ui.Button("Stop tunnel (keep local server)").OnClick(func(){
     if tun!=nil{tun.Stop();tun=nil}
     if srv!=nil{address.Set(srv.URL);status.Set("Local server running")}
    })
    ui.Button("Stop all / revoke token").OnClick(func(){
     stop();shown="";address.Set("");token.Set("");request.Set("No pending request");status.Set("Stopped")
    })
    ui.Text(status)
    ui.Text("Endpoint")
    ui.TextInput(address)
    ui.Text("Bearer token (private; regenerated on restart)")
    ui.TextInput(token)
    ui.Button("Refresh status and pending request").OnClick(refresh)
    ui.Text("Review full JSON before approving. Never approve unknown commands.")
    ui.Text(request)
    ui.Row().Style(s.Gap(8)).Children(func(){
     ui.Button("Approve displayed request once").OnClick(func(){
      if srv!=nil{if srv.Engine.Gate.Decide(shown,true){shown="";request.Set("Approved; refresh for next request")}}
     })
     ui.Button("Deny displayed request").OnClick(func(){
      if srv!=nil{srv.Engine.Gate.Decide(shown,false);shown="";request.Set("Denied")}
     })
    })
   })
  })})
 })
 if err:=mygo.App.Run();err!=nil{log.Print(err);stop();os.Exit(1)}
}
