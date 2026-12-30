package main

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
)

func TestIsolateRefusesScope(t *testing.T) {
	for _, bad := range []string{"../outside.go", ".hidden/a.go", "dir/../x.go", "secrets.env", "go.mod", "path_test.go", "-test.go"} {
		if e := cliIsolate([]string{"-image", "sha256:" + strings.Repeat("1", 64), "-file", "go.mod", "-file", bad, "-target", bad, "demo"}, io.Discard); e == nil {
			t.Fatal(bad)
		}
	}
	if _, _, err := isoCheck(context.Background(), "golang:latest", "", nil); err == nil {
		t.Fatal("mutable tag")
	}
}
func TestOfflineIsolate(t *testing.T) {
	img := os.Getenv("RELAY_TEST_IMAGE")
	if img == "" {
		t.Skip("requires offline runner image")
	}
	d := t.TempDir()
	for k, s := range map[string]string{"go.mod": "module test\ngo 1.27\n", "probe_test.go": `package probe
import("testing";"os";"net")
func TestRestrictions(t *testing.T){
 if os.Geteuid()==0 || os.Getenv("RELAY_SENTINEL")!="" {t.Fatal("privilege or environment escape")}
 if _,e:=os.Stat("/var/run/docker.sock");e==nil{t.Fatal("docker socket")}
 if e:=os.WriteFile("/probe",nil,0600);e==nil{t.Fatal("root writable")}
 xs,e:=net.Interfaces();if e!=nil{t.Fatal(e)}
 for _,x:=range xs{if x.Name!="lo"{t.Fatal("external network")}}
 if e:=os.WriteFile("scratch",nil,0600);e!=nil{t.Fatal(e)}
}`} {
		if e := os.WriteFile(d+"/"+k, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("RELAY_SENTINEL", "do-not-forward")
	out, ok, err := isoCheck(context.Background(), img, d, []string{"go.mod", "probe_test.go"})
	if err != nil || !ok {
		t.Fatal(out, err)
	}
	if _, e := os.Stat(d + "/scratch"); !os.IsNotExist(e) {
		t.Fatal("host modified")
	}
}

func TestIsoAppendTests(t *testing.T) {
	old := "package sample\n\nfunc TestExisting() {}\n"
	if !isoAppendTests([]byte(old), []byte(old+"\nfunc TestAdded() {}\n")) {
		t.Fatal("valid append refused")
	}
	for _, s := range []string{old, old + "func init() {}", old + "func TestMain() {}", old + "var x=1", "package sample\nfunc TestAdded() {}"} {
		if isoAppendTests([]byte(old), []byte(s)) {
			t.Fatal(s)
		}
	}
}
