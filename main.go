package main

import (
	"log"
	"os"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/stevessr/web-mcp/internal/settings"
)

func main() {
	lang := consoleLanguage(os.Getenv("WEB_MCP_LANG"))
	done := make(chan struct{})
	var once sync.Once
	var c *console
	closeConsole := func() {
		once.Do(func() { close(done) })
		if c != nil {
			c.close()
		}
	}
	defer closeConsole()
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) { closeConsole() })
	mygo.App.WhenReady(func() {
		var window *mygo.Window
		window = mygo.NewWindow(mygo.WindowOptions{
			Title: lang.text("Web-MCP · 本机控制台", "Web-MCP · Local Console"),
			Width: 760, Height: 690, MinWidth: 520, MinHeight: 450,
			Content: ui.View(func() {
				prefs, err := settings.Load()
				c = newConsole(lang, prefs, err)
				c.configureModel()
				c.pickWorkspace = func() {
					paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
						Parent: window, Directory: true,
						Title: lang.text("选择专用工作目录", "Choose a dedicated workspace"),
					})
					if err != nil {
						c.status.Set(lang.text("无法打开目录选择器：", "Could not open folder picker: ") + err.Error())
					} else if len(paths) > 0 {
						c.dir.Set(paths[0])
					}
				}
				c.render()
				go func(view *console) {
					ticker := time.NewTicker(500 * time.Millisecond)
					defer ticker.Stop()
					for {
						select {
						case <-done:
							return
						case <-ticker.C:
							mygo.RunOnMain(func() {
								select {
								case <-done:
								default:
									view.refresh()
								}
							})
						}
					}
				}(c)
			}),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Print(err)
		closeConsole()
		os.Exit(1)
	}
}
