package settings

import (
 "encoding/json"
 "errors"
 "os"
 "path/filepath"
 "runtime"
)

type Settings struct {
 Shell string `json:"shell"`
 Persistent bool `json:"persistent"`
}

func Default() Settings {
 if runtime.GOOS=="windows"{return Settings{Shell:"pwsh"}}
 return Settings{Shell:"sh"}
}

func (s Settings) Validate() error {
 switch s.Shell{case "pwsh","fish","bash","sh":return nil}
 return errors.New("shell must be pwsh, fish, bash or sh")
}

func path() (string,error) {
 dir,err:=os.UserConfigDir();if err!=nil{return "",err}
 return filepath.Join(dir,"web-mcp","settings.json"),nil
}

func Load() (Settings,error) {
 p,err:=path();if err!=nil{return Default(),err}
 b,err:=os.ReadFile(p)
 if errors.Is(err,os.ErrNotExist){return Default(),nil}
 if err!=nil{return Default(),err}
 var s Settings
 if err=json.Unmarshal(b,&s);err!=nil{return Default(),err}
 if err=s.Validate();err!=nil{return Default(),err}
 return s,nil
}

func Save(s Settings) error {
 if err:=s.Validate();err!=nil{return err}
 p,err:=path();if err!=nil{return err}
 if err=os.MkdirAll(filepath.Dir(p),0700);err!=nil{return err}
 b,err:=json.MarshalIndent(s,"","  ");if err!=nil{return err}
 tmp,err:=os.CreateTemp(filepath.Dir(p),".settings-*");if err!=nil{return err}
 defer os.Remove(tmp.Name())
 if _,err=tmp.Write(b);err!=nil{tmp.Close();return err}
 if err=tmp.Close();err!=nil{return err}
 return os.Rename(tmp.Name(),p)
}
