package settings

import "testing"

func TestValidation(t *testing.T){
 if err:=Default().Validate();err!=nil{t.Fatal(err)}
 for _,shell:=range []string{"pwsh","sh","bash","fish"}{
  if err:=(Settings{Shell:shell}).Validate();err!=nil{t.Fatal(err)}
 }
 if err:=(Settings{Shell:"unknown"}).Validate();err==nil{t.Fatal("unknown shell accepted")}
}
