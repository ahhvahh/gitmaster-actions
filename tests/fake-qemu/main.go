// fake-qemu is a test-only wire protocol simulator. It never starts a VM,
// invokes a guest command on the host, or creates a usable disk image.
package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type request struct {
	Execute string `json:"execute"`
	Arguments map[string]json.RawMessage `json:"arguments"`
	ID json.RawMessage `json:"id"`
}

type protocolError struct {
	Class string `json:"class"`
	Desc string `json:"desc"`
}

type simulator struct {
	mu sync.Mutex
	nextPID int
	nextHandle int
	processes map[int]int // PID -> status polls
	handles map[int]bool
}

func main() {
	if err:=run();err!=nil {
		fmt.Fprintln(os.Stderr,"fake-qemu:",err)
		os.Exit(1)
	}
}

func run() error {
	mode:=filepath.Base(os.Args[0])
	args:=os.Args[1:]
	if mode=="fake-qemu" {
		if len(args)==0{return errors.New("expected qemu-img or qemu-system-x86_64")}
		mode,args=args[0],args[1:]
	}
	if err:=record(mode,args);err!=nil{return err}
	if mode=="qemu-img" {
		if os.Getenv("FAKE_QEMU_SCENARIO")=="image-error" {
			return errors.New("simulated qemu-img failure")
		}
		if len(args)!=8 || args[0]!="create" || args[1]!="-f" || args[2]!="qcow2" ||
			args[3]!="-F" || args[4]!="qcow2" || args[5]!="-b" {
			return errors.New("unsupported qemu-img arguments")
		}
		// A four-byte marker, deliberately NOT a usable QCOW2.
		// Only create the named overlay; never alter the supplied base.
		f,err:=os.OpenFile(args[7],os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
		if err!=nil{return err}
		_,err=f.Write([]byte{'Q','F','I',0xfb})
		return errors.Join(err,f.Close())
	}
	if mode!="qemu-system-x86_64" {return fmt.Errorf("unknown fake executable %q",mode)}
	if os.Getenv("FAKE_QEMU_SCENARIO")=="startup-error" {return errors.New("simulated QEMU startup failure")}
	qmp,agent:=socketPaths(args)
	if qmp==""{return errors.New("missing -qmp unix socket")}
	s:=&simulator{nextPID:100,nextHandle:1,processes:map[int]int{},handles:map[int]bool{}}
	qmpListener,err:=listen(qmp)
	if err!=nil{return err}
	defer qmpListener.Close()
	go s.accept(qmpListener,true)
	if agent!=""{
		l,err:=listen(agent)
		if err!=nil{return err}
		defer l.Close()
		go s.accept(l,false)
	}
	quit:=make(chan os.Signal,1)
	signal.Notify(quit,os.Interrupt,syscall.SIGTERM)
	defer signal.Stop(quit)
	<-quit
	return nil
}

func record(mode string,args []string)error{
	path:=os.Getenv("FAKE_QEMU_ARGV_LOG")
	if path==""{return nil}
	f,err:=os.OpenFile(path,os.O_CREATE|os.O_APPEND|os.O_WRONLY,0600)
	if err!=nil{return err}
	// One append write per invocation allows checking CPU, RAM and backing image.
	line,err:=json.Marshal(map[string]any{"program":mode,"args":args})
	if err!=nil{_ = f.Close();return err}
	_,err=f.Write(append(line,'\n'))
	return errors.Join(err,f.Close())
}

func socketPaths(args []string)(qmp,agent string){
	for i:=0;i+1<len(args);i++{
		switch args[i]{
		case "-qmp":
			value:=strings.Split(args[i+1],",")[0]
			qmp=strings.TrimPrefix(value,"unix:")
		case "-chardev":
			fields:=strings.Split(args[i+1],",")
			if fields[0]!="socket"{continue}
			var id,path string
			for _,field:=range fields[1:]{
				key,value,ok:=strings.Cut(field,"=")
				if !ok{continue}
				switch key{case "id":id=value;case "path":path=value}
			}
			if id=="qga"||id=="guest-agent"{agent=path}
		}
	}
	return
}

func listen(path string)(*net.UnixListener,error){
	// Do not unlink a pre-existing path: a test must provide a private directory.
	l,err:=net.ListenUnix("unix",&net.UnixAddr{Name:path,Net:"unix"})
	if err!=nil{return nil,err}
	if err=os.Chmod(path,0600);err!=nil{_ = l.Close();return nil,err}
	return l,nil
}

func(s *simulator) accept(l net.Listener,qmp bool){
	for{
		c,err:=l.Accept()
		if err!=nil{return}
		go s.serve(c,qmp)
	}
}

func(s *simulator) serve(c net.Conn,qmp bool){
	defer c.Close()
	r:=bufio.NewReaderSize(c,64<<10)
	enc:=json.NewEncoder(c)
	if qmp{
		err:=enc.Encode(map[string]any{"QMP":map[string]any{
			"version":map[string]any{"qemu":map[string]int{"major":9,"minor":2,"micro":0},"package":"fake-qemu"},
			"capabilities":[]string{},
		}})
		if err!=nil{return}
	}
	negotiated:=false
	for{
		_ = c.SetDeadline(time.Now().Add(2*time.Minute))
		// Limit a request to 64 KiB. QMP uses newline-delimited JSON.
		line,err:=r.ReadSlice('\n')
		if err!=nil{return}
		line=bytes.TrimSpace(line)
		line=bytes.TrimPrefix(line,[]byte{0xff})
		var req request
		if err=json.Unmarshal(line,&req);err!=nil{return}
		scenario:=os.Getenv("FAKE_QEMU_SCENARIO")
		target:=qmp&&req.Execute=="query-status" || !qmp&&req.Execute!="guest-sync"&&req.Execute!="guest-sync-delimited"
		if target{
			switch scenario{
			case "disconnect":return
			case "malformed":_,_ = io.WriteString(c,"not-json\n");return
			case "timeout":
				// No reply; wait for the client to close the connection.
				_,_ = io.Copy(io.Discard,r)
				return
			}
		}
		resp:=map[string]any{}
		if len(req.ID)!=0{resp["id"]=req.ID}
		var result any
		var failure *protocolError
		if qmp{
			if !negotiated && req.Execute!="qmp_capabilities" {
				failure=&protocolError{"CommandNotFound","capabilities not negotiated"}
			}else{
				result,failure=s.qmp(req,scenario)
				if req.Execute=="qmp_capabilities"&&failure==nil{negotiated=true}
			}
		}else{
			result,failure=s.guest(req,scenario)
		}
		if failure!=nil{resp["error"]=failure}else{resp["return"]=result}
		if req.Execute=="guest-sync-delimited"&&!qmp {
			if _,err=c.Write([]byte{0xff});err!=nil{return}
		}
		if err=enc.Encode(resp);err!=nil{return}
	}
}

func(s *simulator) qmp(req request,scenario string)(any,*protocolError){
	switch req.Execute{
	case "qmp_capabilities":return map[string]any{},nil
	case "query-status":
		if scenario=="qmp-error"{return nil,&protocolError{"GenericError","simulated query-status error"}}
		state:="running"
		if scenario=="paused"{state="paused"}
		return map[string]any{"status":state,"running":state=="running","singlestep":false},nil
	default:return nil,&protocolError{"CommandNotFound","unsupported fake QMP command: "+req.Execute}
	}
}

func(s *simulator) guest(req request,scenario string)(any,*protocolError){
	if req.Execute=="guest-sync"||req.Execute=="guest-sync-delimited"{
		var id int64
		if json.Unmarshal(req.Arguments["id"],&id)!=nil{return nil,badArgs()}
		return id,nil
	}
	if scenario=="qga-error"{return nil,&protocolError{"GenericError","simulated guest agent error"}}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch req.Execute{
	case "guest-ping":return map[string]any{},nil
	case "guest-exec":
		var path string
		if json.Unmarshal(req.Arguments["path"],&path)!=nil||path==""{return nil,badArgs()}
		pid:=s.nextPID
		s.nextPID++
		s.processes[pid]=0
		return map[string]int{"pid":pid},nil
	case "guest-exec-status":
		var pid int
		if json.Unmarshal(req.Arguments["pid"],&pid)!=nil{return nil,badArgs()}
		polls,ok:=s.processes[pid]
		if !ok{return nil,&protocolError{"GenericError","unknown guest PID"}}
		if polls==0{s.processes[pid]++;return map[string]bool{"exited":false},nil}
		delete(s.processes,pid)
		exit:=0
		if scenario=="guest-exit"{exit=7}
		out,stderr:="fake stdout\n",""
		if exit!=0{stderr="fake stderr\n"}
		result:=map[string]any{"exited":true,"exitcode":exit,
			"out-data":base64.StdEncoding.EncodeToString([]byte(out)),
			"err-data":base64.StdEncoding.EncodeToString([]byte(stderr))}
		if scenario=="truncated"{result["out-truncated"]=true}
		return result,nil
	case "guest-file-open":
		var path string
		if json.Unmarshal(req.Arguments["path"],&path)!=nil||path==""{return nil,badArgs()}
		h:=s.nextHandle
		s.nextHandle++
		s.handles[h]=true
		return h,nil
	case "guest-file-write","guest-file-close","guest-file-flush":
		var h int
		if json.Unmarshal(req.Arguments["handle"],&h)!=nil||!s.handles[h]{return nil,badArgs()}
		if req.Execute=="guest-file-close"{delete(s.handles,h);return map[string]any{},nil}
		if req.Execute=="guest-file-flush"{return map[string]any{},nil}
		var data string
		if json.Unmarshal(req.Arguments["buf-b64"],&data)!=nil{return nil,badArgs()}
		decoded,err:=base64.StdEncoding.DecodeString(data)
		if err!=nil{return nil,badArgs()}
		n:=len(decoded)
		if scenario=="partial-write"&&n>0{n--}
		return map[string]any{"count":n,"eof":false},nil
	default:return nil,&protocolError{"CommandNotFound","unsupported fake QGA command: "+req.Execute}
	}
}

func badArgs()*protocolError{return &protocolError{"GenericError","invalid or missing argument"}}
