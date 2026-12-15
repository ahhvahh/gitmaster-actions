package main

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"testing"
	"time"
)

// These cases check the simulator's QGA wire contract independently of the
// production QGA client, which has not yet been implemented.
func TestGuestAgentWireScenarios(t *testing.T){
	for _,scenario:=range []string{"ok","guest-exit","qga-error","truncated","partial-write","disconnect","malformed","timeout"}{
		t.Run(scenario,func(t *testing.T){
			t.Setenv("FAKE_QEMU_SCENARIO",scenario)
			s:=&simulator{nextPID:100,nextHandle:1,processes:map[int]int{},handles:map[int]bool{}}
			client,server:=net.Pipe()
			finished:=make(chan struct{})
			go func(){defer close(finished);s.serve(server,false)}()
			defer func(){_ = client.Close();<-finished}()
			_ = client.SetDeadline(time.Now().Add(3*time.Second))
			enc,dec:=json.NewEncoder(client),json.NewDecoder(client)
			call:=func(name string,args map[string]any)map[string]json.RawMessage{
				t.Helper()
				if err:=enc.Encode(map[string]any{"execute":name,"arguments":args,"id":name});err!=nil{t.Fatal(err)}
				var reply map[string]json.RawMessage
				if err:=dec.Decode(&reply);err!=nil{t.Fatal(err)}
				var id string
				if err:=json.Unmarshal(reply["id"],&id);err!=nil||id!=name{t.Fatalf("bad response ID: %v",reply)}
				return reply
			}
			sync:=call("guest-sync",map[string]any{"id":123})
			if string(sync["return"])!="123"{t.Fatalf("sync: %v",sync)}
			if scenario=="disconnect"||scenario=="malformed"||scenario=="timeout"{
				_ = client.SetDeadline(time.Now().Add(300*time.Millisecond))
				if err:=enc.Encode(map[string]string{"execute":"guest-ping"});err!=nil{t.Fatal(err)}
				var reply any
				err:=dec.Decode(&reply)
				if err==nil{t.Fatalf("expected transport failure: %v",reply)}
				if scenario=="timeout"{
					e,ok:=err.(net.Error)
					if !ok||!e.Timeout(){t.Fatalf("expected timeout: %v",err)}
				}
				return
			}
			ping:=call("guest-ping",nil)
			if scenario=="qga-error"{
				if len(ping["error"])==0{t.Fatalf("expected agent error: %v",ping)}
				return
			}
			if string(ping["return"])!="{}"{t.Fatalf("ping: %v",ping)}
			if scenario=="partial-write"||scenario=="ok"{
				var handle int
				r:=call("guest-file-open",map[string]any{"path":"/workspace/file","mode":"w"})
				if err:=json.Unmarshal(r["return"],&handle);err!=nil||handle<1{t.Fatalf("open: %v",r)}
				r=call("guest-file-write",map[string]any{"handle":handle,"buf-b64":base64.StdEncoding.EncodeToString([]byte("abc"))})
				var written struct{Count int `json:"count"`}
				if err:=json.Unmarshal(r["return"],&written);err!=nil{t.Fatal(err)}
				want:=3
				if scenario=="partial-write"{want=2}
				if written.Count!=want{t.Fatalf("wrote %d want %d",written.Count,want)}
				if len(call("guest-file-close",map[string]any{"handle":handle})["error"])!=0{t.Fatal("close failed")}
				if scenario=="partial-write"{return}
			}
			r:=call("guest-exec",map[string]any{"path":"/bin/sh","arg":[]string{"-c","exit 0"},"capture-output":true})
			var proc struct{PID int `json:"pid"`}
			if err:=json.Unmarshal(r["return"],&proc);err!=nil||proc.PID<1{t.Fatalf("exec: %v",r)}
			r=call("guest-exec-status",map[string]any{"pid":proc.PID})
			if string(r["return"])!="{\"exited\":false}"{t.Fatalf("first poll: %v",r)}
			r=call("guest-exec-status",map[string]any{"pid":proc.PID})
			var status struct{
				Exited bool `json:"exited"`
				ExitCode int `json:"exitcode"`
				Out string `json:"out-data"`
				Err string `json:"err-data"`
				Truncated bool `json:"out-truncated"`
			}
			if err:=json.Unmarshal(r["return"],&status);err!=nil{t.Fatal(err)}
			want:=0
			if scenario=="guest-exit"{want=7}
			if !status.Exited||status.ExitCode!=want||status.Truncated!=(scenario=="truncated"){t.Fatalf("unexpected exit: %+v",status)}
			out,err:=base64.StdEncoding.DecodeString(status.Out)
			if err!=nil||string(out)!="fake stdout\n"{t.Fatalf("stdout %q %v",out,err)}
			if want!=0{
				out,err=base64.StdEncoding.DecodeString(status.Err)
				if err!=nil||string(out)!="fake stderr\n"{t.Fatalf("stderr %q %v",out,err)}
			}
		})
	}
}
