package gitmasteractions

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Exercises the actual profile loader and native QEMU process controller.
// No real QEMU, VM, KVM device or OS image is used.
func TestNativeQEMUWithFake(t *testing.T) {
	if runtime.GOOS!="linux" || runtime.GOARCH!="amd64" {
		if os.Getenv("GITMASTER_REQUIRE_FAKE_QEMU")=="1" {t.Fatal("fake QEMU suite requires Linux amd64")}
		t.Skip("native QEMU controller requires Linux amd64")
	}
	// Keep socket paths shorter than the Unix-domain address limit.
	root,err:=os.MkdirTemp("/tmp","gmq-")
	if err!=nil{t.Fatal(err)}
	t.Cleanup(func(){if err:=os.RemoveAll(root);err!=nil{t.Error(err)}})
	bin:=filepath.Join(root,"bin")
	if err=os.Mkdir(bin,0700);err!=nil{t.Fatal(err)}
	fake:=filepath.Join(bin,"fake-qemu")
	buildCtx,cancelBuild:=context.WithTimeout(context.Background(),2*time.Minute)
	defer cancelBuild()
	build:=exec.CommandContext(buildCtx,"go","build","-o",fake,"../tests/fake-qemu")
	if output,err:=build.CombinedOutput();err!=nil{t.Fatalf("build fake QEMU: %v: %s",err,output)}
	for _,name:=range []string{"qemu-img","qemu-system-x86_64"}{
		if err=os.Symlink(fake,filepath.Join(bin,name));err!=nil{t.Fatal(err)}
	}
	t.Setenv("PATH",bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _,name:=range []string{"qemu-img","qemu-system-x86_64"}{
		got,err:=exec.LookPath(name)
		if err!=nil||got!=filepath.Join(bin,name){t.Fatalf("refusing non-fake executable: %q %v",got,err)}
	}
	base:=filepath.Join(root,"base.qcow2")
	original:=[]byte{'Q','F','I',0xfb,1,2,3}
	if err=os.WriteFile(base,original,0600);err!=nil{t.Fatal(err)}
	profiles:=filepath.Join(root,"profiles.yaml")
	yaml:="profiles:\n  - name: ci-go\n    image_path: "+base+"\n    memory_mib: 4096\n    vcpus: 3\n    workspace: /workspace\n"
	if err=os.WriteFile(profiles,[]byte(yaml),0600);err!=nil{t.Fatal(err)}
	state:=filepath.Join(root,"state")
	if err=os.Mkdir(state,0700);err!=nil{t.Fatal(err)}

	for _,scenario:=range []string{"ok","image-error","startup-error","qmp-error","paused","timeout","disconnect","malformed"} {
		t.Run(scenario,func(t *testing.T){
			log:=filepath.Join(root,scenario+".jsonl")
			t.Setenv("FAKE_QEMU_SCENARIO",scenario)
			t.Setenv("FAKE_QEMU_ARGV_LOG",log)
			wait:=5*time.Second
			if scenario=="qmp-error"||scenario=="paused"||scenario=="timeout"||scenario=="disconnect"||scenario=="malformed"{wait=2*time.Second}
			ctx,cancel:=context.WithTimeout(context.Background(),wait)
			defer cancel()
			vm,err:=StartNativeQEMU(ctx,profiles,state,"ci-go")
			if vm!=nil{
				defer func(){
					c,done:=context.WithTimeout(context.Background(),5*time.Second)
					defer done()
					if e:=vm.Stop(c);e!=nil{t.Error(e)}
				}()
			}
			if scenario=="ok" {
				if err!=nil||vm==nil{t.Fatalf("provisioning: %v",err)}
				got,e:=vm.Status(ctx)
				if e!=nil||got!="running"{t.Fatalf("status=%q err=%v",got,e)}
				c,done:=context.WithTimeout(context.Background(),5*time.Second)
				defer done()
				if e=vm.Stop(c);e!=nil{t.Fatal(e)}
				if e=vm.Stop(c);e!=nil{t.Fatalf("idempotent stop: %v",e)}
				assertFakeQEMUArgs(t,log,base)
			}else{
				if err==nil||vm!=nil{t.Fatalf("expected provisioning failure, vm=%v err=%v",vm,err)}
				switch scenario {
				case "image-error":
					if !strings.Contains(err.Error(),"simulated qemu-img failure"){t.Fatal(err)}
				case "startup-error":
					if !strings.Contains(err.Error(),"simulated QEMU startup failure"){t.Fatal(err)}
				default:
					if !errors.Is(err,context.DeadlineExceeded){t.Fatalf("expected deadline: %v",err)}
				}
				// Confirm the fake executable was actually invoked.
				if _,e:=os.Stat(log);e!=nil{t.Fatalf("missing fake invocation: %v",e)}
			}
			entries,e:=os.ReadDir(state)
			if e!=nil||len(entries)!=0{t.Fatalf("unclean state directory: %v %v",entries,e)}
			current,e:=os.ReadFile(base)
			if e!=nil||string(current)!=string(original){t.Fatalf("base changed: %x %v",current,e)}
		})
	}
	t.Run("unknown-profile",func(t *testing.T){
		log:=filepath.Join(root,"unknown.jsonl")
		t.Setenv("FAKE_QEMU_ARGV_LOG",log)
		vm,err:=StartNativeQEMU(context.Background(),profiles,state,"missing")
		if err==nil||vm!=nil||!strings.Contains(err.Error(),"not in the administrator catalog"){t.Fatalf("vm=%v err=%v",vm,err)}
		if _,err=os.Stat(log);!errors.Is(err,os.ErrNotExist){t.Fatalf("unexpected QEMU invocation: %v",err)}
	})
}

func assertFakeQEMUArgs(t *testing.T,log,base string){
	t.Helper()
	f,err:=os.Open(log)
	if err!=nil{t.Fatal(err)}
	defer f.Close()
	scan:=bufio.NewScanner(f)
	type invocation struct{Program string `json:"program"`; Args []string `json:"args"`}
	var calls []invocation
	for scan.Scan(){
		var c invocation
		if err:=json.Unmarshal(scan.Bytes(),&c);err!=nil{t.Fatal(err)}
		calls=append(calls,c)
	}
	if err=scan.Err();err!=nil{t.Fatal(err)}
	if len(calls)!=2||calls[0].Program!="qemu-img"||calls[1].Program!="qemu-system-x86_64"{t.Fatalf("unexpected calls: %v",calls)}
	pair:=func(args []string,k,v string)bool{
		for i:=0;i+1<len(args);i++{if args[i]==k&&args[i+1]==v{return true}}
		return false
	}
	if !pair(calls[0].Args,"-b",base)||!pair(calls[0].Args,"-F","qcow2"){t.Fatalf("incorrect base: %v",calls[0])}
	for k,v:=range map[string]string{"-smp":"3","-m":"4096M","-accel":"kvm","-nic":"none","-drive":"file=overlay.qcow2,format=qcow2,if=virtio"}{
		if !pair(calls[1].Args,k,v){t.Errorf("missing %s %s: %v",k,v,calls[1])}
	}
}
