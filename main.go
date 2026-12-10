package main

import(
 "log"
 "os"
 "time"
 "sync"
 "strconv"

 "github.com/stevessr/web-mcp/internal/diagnostics"
 "github.com/stevessr/web-mcp/internal/settings"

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
 done:=make(chan struct{})
 var closeOnce sync.Once
 endRefresh:=func(){closeOnce.Do(func(){close(done)})}
 defer endRefresh()
 mygo.App.OnWillQuit(func(_ *mygo.QuitEvent){endRefresh();stop()})
 mygo.App.WhenReady(func(){
  mygo.NewWindow(mygo.WindowOptions{Title:"Web-MCP",Content:ui.View(func(){
   preferences,prefErr:=settings.Load()
   defaultShell:=ui.NewSignal(preferences.Shell)
   idleSeconds:=ui.NewSignal(strconv.Itoa(int(preferences.IdleTimeout().Seconds())))
   shellStatus:=ui.NewSignal("No retained shell")
   persistentMode:=ui.NewSignal("off")
   if preferences.Persistent{persistentMode.Set("on")}
   activeShell:=ui.NewSignal("No active shell configuration")
   prefStatus:=ui.NewSignal("Shell settings apply on the next local server start")
   if prefErr!=nil{prefStatus.Set("Settings load failed: "+prefErr.Error())}
   dir:=ui.NewSignal("")
   domain:=ui.NewSignal("")
   config:=ui.NewSignal("")
   name:=ui.NewSignal("")
   status:=ui.NewSignal("Stopped — no network access")
   address:=ui.NewSignal("")
   token:=ui.NewSignal("")
   request:=ui.NewSignal("No pending request")
   dependencies:=ui.NewSignal(diagnostics.Report())
   pendingStatus:=ui.NewSignal("No pending request")
   activity:=ui.NewSignal("No activity recorded")
   var shown string
   refresh:=func(){
    if srv==nil{return}
    activity.Set(srv.Engine.Gate.ActivityText())
    shellStatus.Set(srv.Engine.ShellStatus())
    id,detail:=srv.Engine.Gate.Snapshot()
    // Automatic polling must not silently switch the request bound to the approval buttons.
    if shown!="" && shown!=id {shown="";request.Set("Displayed request expired or completed. Review the next request explicitly.")}
    if id==""{pendingStatus.Set(detail)}else{pendingStatus.Set("Request waiting for local review")}
    if tun!=nil{a,state:=tun.Status();if a==""{address.Set(srv.URL)}else{address.Set(a)};status.Set(state);if !tun.Running(){tun=nil}}
   }
   review:=func(){
    if srv==nil{return}
    id,detail:=srv.Engine.Gate.Snapshot()
    shown=id
    request.Set(detail)
   }
   go func(){
    ticker:=time.NewTicker(500*time.Millisecond)
    defer ticker.Stop()
    for{
     select{
     case <-done:return
     case <-ticker.C:
      mygo.RunOnMain(func(){select{case <-done:return;default:refresh()}})
     }
    }
   }()
   ui.ScrollView().Style(s.Width(s.Fill),s.Height(s.Fill),s.Gap(8),s.Padding(16)).Children(func(){
    ui.Text("Web-MCP / Local operator console").Style(s.FontSize(22))
    ui.Text("Choose a dedicated workspace. Every tool call requires local approval.")
    ui.Text("Runtime availability")
    ui.Text(dependencies)
    ui.Button("Rescan installed runtimes").OnClick(func(){dependencies.Set(diagnostics.Report())})
    ui.Text("Default shell (saved locally)")
    ui.TextInput(defaultShell).Placeholder("pwsh / bash / fish / sh")
    ui.Text("Retain approved shell state (on/off; off recommended)")
    ui.TextInput(persistentMode).Placeholder("on / off")
    ui.Text("Retained shell idle timeout (30–120 seconds)")
    ui.TextInput(idleSeconds).Placeholder("120")
    ui.Button("Save shell preferences").OnClick(func(){
     if persistentMode.Peek()!="on"&&persistentMode.Peek()!="off"{prefStatus.Set("Mode must be on or off");return}
     seconds,err:=strconv.Atoi(idleSeconds.Peek());if err!=nil||seconds<30||seconds>120{prefStatus.Set("Idle timeout must be 30–120 seconds");return}
     next:=settings.Settings{Shell:defaultShell.Peek(),Persistent:persistentMode.Peek()=="on",IdleSeconds:seconds}
     if err:=settings.Save(next);err!=nil{prefStatus.Set(err.Error());return}
     preferences=next
     prefStatus.Set("Saved. Stop and restart local MCP to apply.")
    })
    ui.Text(prefStatus)
    ui.Text(activeShell)
    ui.Text(shellStatus)
    ui.Button("Reset retained shell").OnClick(func(){
     if srv==nil{prefStatus.Set("No local server running");return}
     if srv.Engine.ResetShell(){prefStatus.Set("Retained shell cleared")}else{prefStatus.Set("Shell busy; stop the service to cancel")}
    })
    ui.TextInput(dir).Placeholder("Absolute workspace directory")
    ui.PrimaryButton("Start local MCP").OnClick(func(){
     if srv!=nil{return}
     if dir.Peek()==""{status.Set("Choose a workspace first");return}
     var err error
     srv,err=server.StartWithSettings(dir.Peek(),preferences);if err!=nil{status.Set(err.Error());return}
     activity.Set("No activity recorded")
     status.Set("Local server running");address.Set(srv.URL);token.Set(srv.Token)
     mode:="fresh process";if preferences.Persistent{mode="retained session"}
     activeShell.Set("Active shell: "+preferences.Shell+" / "+mode)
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
     previous:=srv
     stop()
     if previous!=nil{activity.Set(previous.Engine.Gate.ActivityText())}
     shellStatus.Set("No retained shell");activeShell.Set("No active shell configuration");shown="";address.Set("");token.Set("");request.Set("No pending request");pendingStatus.Set("No pending request");status.Set("Stopped")
    })
    ui.Text(status)
    ui.Text("Endpoint")
    ui.TextInput(address)
    ui.Text("Bearer token (private; regenerated on restart)")
    ui.TextInput(token)
    ui.Text(pendingStatus)
    ui.Button("Review pending request").OnClick(review)
    ui.Button("Refresh connection status").OnClick(refresh)
    ui.Text("Review full JSON before approving. Never approve unknown commands.")
    ui.Text(request)
    ui.Row().Style(s.Gap(8)).Children(func(){
     ui.Button("Approve displayed request once").OnClick(func(){
      if srv!=nil{if srv.Engine.Gate.Decide(shown,true){shown="";request.Set("Approved; review the next request explicitly")}}
     })
     ui.Button("Deny displayed request").OnClick(func(){
      if srv!=nil && srv.Engine.Gate.Decide(shown,false){shown="";request.Set("Denied")}
     })
    })
    ui.Text("Recent local activity (metadata only)").Style(s.FontSize(16))
    ui.Button("Clear activity").OnClick(func(){if srv!=nil{srv.Engine.Gate.ClearHistory()};activity.Set("No activity recorded")})
    ui.Text(activity)
   })
  })})
 })
 if err:=mygo.App.Run();err!=nil{log.Print(err);stop();os.Exit(1)}
}
