package qemu

import (
	"encoding/json"
	"net"
	"reflect"
	"testing"
	"time"
)

func TestArgsUseProfileAndKVM(t *testing.T){
	a:=args(4,8192)
	for k,v:=range map[string]string{"-smp":"4","-m":"8192M","-accel":"kvm","-nic":"none","-drive":"file=overlay.qcow2,format=qcow2,if=virtio","-qmp":"unix:qmp.sock,server=on,wait=off"}{
		found:=false
		for j:=0;j+1<len(a);j++{if a[j]==k && a[j+1]==v{found=true}}
		if !found{t.Errorf("missing %s %s in %v",k,v,a)}
	}
}

func TestQMPStatus(t *testing.T){
	client,server:=net.Pipe()
	defer client.Close()
	defer server.Close()
	_ = client.SetDeadline(time.Now().Add(3*time.Second))
	_ = server.SetDeadline(time.Now().Add(3*time.Second))
	done:=make(chan error,1)
	go func(){
		e,d:=json.NewEncoder(server),json.NewDecoder(server)
		if err:=e.Encode(map[string]any{"QMP":map[string]any{}});err!=nil{done<-err;return}
		for _,name:=range []string{"qmp_capabilities","query-status"}{
			var request map[string]string
			if err:=d.Decode(&request);err!=nil{done<-err;return}
			want:=map[string]string{"execute":name,"id":name}
			if !reflect.DeepEqual(request,want){t.Errorf("request %v want %v",request,want)}
			if err:=e.Encode(map[string]any{"event":"RESUME"});err!=nil{done<-err;return}
			ret:=map[string]any{}
			if name=="query-status"{ret["status"]="running"}
			if err:=e.Encode(map[string]any{"return":ret,"id":name});err!=nil{done<-err;return}
		}
		done<-nil
	}()
	got,err:=status(client)
	if err!=nil || got!="running"{t.Fatalf("status=%q err=%v",got,err)}
	if err:=<-done;err!=nil{t.Fatal(err)}
}
