package diagnostics

import (
 "os/exec"
 "strings"
)

// Report only availability; do not launch installed programs or reveal their paths.
func Report() string {
 var b strings.Builder
 for _,name:=range []string{"cloudflared","pwsh","sh","bash","fish","node","bun"} {
  _,err:=exec.LookPath(name)
  state:="available"
  if err!=nil{state="not found on PATH"}
  b.WriteString(name+": "+state+"\n")
 }
 b.WriteString("moejs: embedded")
 return b.String()
}
