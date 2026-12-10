package server

import(
 "net/http"
 "net/http/httptest"
 "testing"
)
func TestAuthentication(t *testing.T){
 h:=auth("secret",http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){w.WriteHeader(204)}))
 for _,tc:=range []struct{token,origin,method string;want int}{
  {"","","POST",401},{"Bearer secret","https://example.org","POST",403},{"Bearer secret","","GET",405},{"Bearer secret","","POST",204},
 }{
  r:=httptest.NewRequest(tc.method,"http://localhost/mcp",nil)
  r.Header.Set("Authorization",tc.token);r.Header.Set("Origin",tc.origin)
  w:=httptest.NewRecorder();h.ServeHTTP(w,r)
  if w.Code!=tc.want{t.Fatalf("got %d want %d",w.Code,tc.want)}
 }
}
