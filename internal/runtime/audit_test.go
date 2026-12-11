package runtime

import (
 "context"
 "strings"
 "testing"
)

func TestAuditMetadataOnly(t *testing.T){
 e,err:=Open(t.TempDir());if err!=nil{t.Fatal(err)}
 defer e.Close()
 _,err=approved(t,e,func(ctx context.Context)(Result,error){
  return e.Gate.Approve(ctx,"test",map[string]string{"secret":"do-not-retain"},func(context.Context)(Result,error){return Result{Output:"private-output"},nil})
 })
 if err!=nil{t.Fatal(err)}
 history:=e.Gate.History()
 if len(history)!=4{t.Fatalf("expected 4 events, got %+v",history)}
 for i,state:=range []string{"pending","approved","running","completed"}{if history[i].State!=state||history[i].ID!=history[0].ID{t.Fatalf("unexpected event: %+v",history[i])}}
 report:=e.Gate.ActivityText()
 if strings.Contains(report,"do-not-retain")||strings.Contains(report,"private-output"){t.Fatal("sensitive data retained")}
 history[0].State="changed"
 if e.Gate.History()[0].State!="pending"{t.Fatal("snapshot aliases storage")}
 e.Gate.ClearHistory()
 if len(e.Gate.History())!=0{t.Fatal("clear failed")}
}

func TestAuditCapacity(t *testing.T){
 var g Gate
 for i:=0;i<auditCapacity+10;i++{g.record("id","test","completed",0)}
 if len(g.History())!=auditCapacity{t.Fatal("history capacity not enforced")}
}
