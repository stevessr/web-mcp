package runtime

import (
 "fmt"
 "strings"
 "time"
)

// AuditEvent contains metadata only. Arguments, outputs, credentials and
// arbitrary error messages are deliberately excluded.
type AuditEvent struct {
 At time.Time
 ID string
 Tool string
 State string
 Duration time.Duration
}

const auditCapacity=64

func(g *Gate) recordLocked(id,tool,state string,elapsed time.Duration){
 event:=AuditEvent{At:time.Now(),ID:id,Tool:tool,State:state,Duration:elapsed}
 if len(g.history)==auditCapacity{
  copy(g.history,g.history[1:])
  g.history[len(g.history)-1]=event
 }else{g.history=append(g.history,event)}
}

func(g *Gate) record(id,tool,state string,elapsed time.Duration){
 g.mu.Lock();defer g.mu.Unlock()
 g.recordLocked(id,tool,state,elapsed)
}

func(g *Gate) History()[]AuditEvent{
 g.mu.Lock();defer g.mu.Unlock()
 return append([]AuditEvent(nil),g.history...)
}

func(g *Gate) ClearHistory(){
 g.mu.Lock();defer g.mu.Unlock()
 g.history=nil
}

func(g *Gate) ActivityText()string{
 history:=g.History()
 if len(history)==0{return "No activity recorded"}
 var b strings.Builder
 for i:=len(history)-1;i>=0;i--{
  e:=history[i]
  id:=e.ID
  if len(id)>8{id=id[:8]}
  fmt.Fprintf(&b,"%s  %s  %s  [%s]",e.At.Format("15:04:05"),e.Tool,e.State,id)
  if e.Duration>0{fmt.Fprintf(&b,"  %s",e.Duration.Round(time.Millisecond))}
  b.WriteByte('\n')
 }
 return b.String()
}
