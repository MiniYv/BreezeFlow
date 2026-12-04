package msgparse
import "testing"
func TestCQToSegments(t *testing.T){
 segs:=CQToSegments("[CQ:image,file=/tmp/a.jpg][CQ:at,qq=123]hi")
 if len(segs)!=3 { t.Fatalf("want 3 got %d %v",len(segs),segs) }
 if segs[0]["type"]!="image" { t.Fatalf("first %v",segs[0]) }
 if segs[2]["type"]!="text" { t.Fatalf("last %v",segs[2]) }
 plain:=CQToSegments("你好")
 if len(plain)!=1 || plain[0]["type"]!="text" { t.Fatalf("plain %v",plain) }
}
