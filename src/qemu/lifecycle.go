// Package qemu manages disposable KVM guests directly, without InsulaVM.
// This package provisions guests; it does not yet execute guest workflows.
package qemu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Instance owns one QEMU process and one private overlay directory.
// Do not copy an Instance. Stop must be called even after guest shutdown.
type Instance struct {
	dir string
	cmd *exec.Cmd
	done chan struct{}
	waitErr error // published by closing done
	mu sync.Mutex
	cleaned bool
}

func (i *Instance) ID() string { return filepath.Base(i.dir) }

// Arguments are deliberately fixed: no user-provided host paths, devices,
// arbitrary switches or network are passed through to the QEMU process.
func args(vcpus, memoryMiB int) []string {
	return []string{
		"-no-user-config", "-nodefaults",
		"-machine", "q35", "-accel", "kvm", "-cpu", "host",
		"-smp", strconv.Itoa(vcpus), "-m", strconv.Itoa(memoryMiB)+"M",
		"-display", "none", "-monitor", "none", "-serial", "file:serial.log",
		"-nic", "none", "-no-reboot",
		"-drive", "file=overlay.qcow2,format=qcow2,if=virtio",
		"-boot", "order=c",
		"-qmp", "unix:qmp.sock,server=on,wait=off",
	}
}

// Start boots an administrator-approved x86_64 QCOW2 via a private overlay.
// The caller owns the instance until Stop. Context bounds provisioning,
// not the VM's lifetime. Success confirms QEMU running, not guest readiness.
func Start(ctx context.Context, stateRoot, base string, vcpus, memoryMiB int) (*Instance,error) {
	if runtime.GOOS!="linux" || runtime.GOARCH!="amd64" {
		return nil, errors.New("native QEMU currently requires Linux amd64")
	}
	if vcpus<1 || vcpus>256 || memoryMiB<128 || memoryMiB>1048576 {
		return nil, errors.New("invalid QEMU vCPU or memory allocation")
	}
	if !filepath.IsAbs(base) || strings.ToLower(filepath.Ext(base))!=".qcow2" {
		return nil, errors.New("base must be an absolute QCOW2 filename")
	}
	info,err:=os.Lstat(base)
	if err!=nil{return nil,err}
	if !info.Mode().IsRegular(){return nil,errors.New("base must be a regular file")}
	if !filepath.IsAbs(stateRoot) {return nil,errors.New("state root must be absolute")}
	root,err:=os.Lstat(stateRoot)
	if err!=nil{return nil,err}
	if !root.IsDir() || root.Mode().Perm()&0077!=0 {
		return nil,errors.New("state root must be a private administrator directory")
	}
	if err:=ctx.Err();err!=nil{return nil,err}
	ctx,cancel:=context.WithTimeout(ctx,2*time.Minute)
	defer cancel()
	dir,err:=os.MkdirTemp(stateRoot,"vm-")
	if err!=nil{return nil,err}
	// Linux sockaddr_un limits a pathname to 107 bytes plus terminator.
	if len(filepath.Join(dir,"qmp.sock"))>107 {
		return nil,errors.Join(errors.New("QMP socket path too long"),os.RemoveAll(dir))
	}
	overlay:=filepath.Join(dir,"overlay.qcow2")
	create:=exec.CommandContext(ctx,"qemu-img","create","-f","qcow2","-F","qcow2","-b",base,overlay)
	if out,err:=create.CombinedOutput();err!=nil{
		return nil,errors.Join(fmt.Errorf("qemu-img: %w: %s",err,out),os.RemoveAll(dir))
	}
	log,err:=os.OpenFile(filepath.Join(dir,"qemu.log"),os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
	if err!=nil{return nil,errors.Join(err,os.RemoveAll(dir))}
	cmd:=exec.Command("qemu-system-x86_64",args(vcpus,memoryMiB)...)
	cmd.Dir=dir
	cmd.Stdout=log
	cmd.Stderr=log
	err=cmd.Start()
	_ = log.Close()
	if err!=nil{return nil,errors.Join(err,os.RemoveAll(dir))}
	i:=&Instance{dir:dir,cmd:cmd,done:make(chan struct{})}
	go func(){i.waitErr=cmd.Wait();close(i.done)}()
	tick:=time.NewTicker(100*time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil,i.startFailure(ctx.Err())
		case <-i.done:
			return nil,i.startFailure(fmt.Errorf("QEMU exited before readiness: %v",i.waitErr))
		case <-tick.C:
			status,err:=i.Status(ctx)
			if err==nil && status=="running" {
				if ctx.Err()!=nil{return nil,i.startFailure(ctx.Err())}
				return i,nil
			}
		}
	}
}

func (i *Instance) startFailure(cause error) error {
	// Retain a bounded diagnostic tail in the returned error before cleanup.
	ctx,cancel:=context.WithTimeout(context.Background(),10*time.Second)
	defer cancel()
	f,err:=os.Open(filepath.Join(i.dir,"qemu.log"))
	if err==nil{
		if stat,e:=f.Stat();e==nil{
			n:=stat.Size()
			if n>4096{n=4096}
			buf:=make([]byte,int(n))
			if n>0 {
				read,_:=f.ReadAt(buf,stat.Size()-n)
				if read>0 {cause=fmt.Errorf("%w; QEMU log: %s",cause,buf[:read])}
			}
		}
		_ = f.Close()
	}
	return errors.Join(cause,i.Stop(ctx))
}

// Status uses a private QMP connection; no guest-controlled command is accepted.
func (i *Instance) Status(ctx context.Context)(string,error){
	ctx,cancel:=context.WithTimeout(ctx,2*time.Second)
	defer cancel()
	var d net.Dialer
	conn,err:=d.DialContext(ctx,"unix",filepath.Join(i.dir,"qmp.sock"))
	if err!=nil{return "",err}
	defer conn.Close()
	deadline,_:=ctx.Deadline()
	if err=conn.SetDeadline(deadline);err!=nil{return "",err}
	stop:=context.AfterFunc(ctx,func(){_ = conn.Close()})
	defer stop()
	return status(conn)
}

type message struct {
	QMP json.RawMessage `json:"QMP"`
	Event string `json:"event"`
	Return json.RawMessage `json:"return"`
	Error json.RawMessage `json:"error"`
	ID string `json:"id"`
}

func status(conn net.Conn)(string,error){
	dec:=json.NewDecoder(conn)
	enc:=json.NewEncoder(conn)
	var greeting message
	if err:=dec.Decode(&greeting);err!=nil{return "",err}
	if len(greeting.QMP)==0{return "",errors.New("missing QMP greeting")}
	call:=func(name string)(json.RawMessage,error){
		if err:=enc.Encode(map[string]string{"execute":name,"id":name});err!=nil{return nil,err}
		for{
			var msg message
			if err:=dec.Decode(&msg);err!=nil{return nil,err}
			if msg.Event!=""{continue}
			if msg.ID!=name{return nil,errors.New("unexpected QMP response ID")}
			if len(msg.Error)>0{return nil,fmt.Errorf("QMP %s: %s",name,msg.Error)}
			if len(msg.Return)==0{return nil,errors.New("missing QMP result")}
			return msg.Return,nil
		}
	}
	if _,err:=call("qmp_capabilities");err!=nil{return "",err}
	raw,err:=call("query-status")
	if err!=nil{return "",err}
	var result struct{Status string `json:"status"`}
	if err=json.Unmarshal(raw,&result);err!=nil{return "",err}
	if result.Status==""{return "",errors.New("missing QEMU status")}
	return result.Status,nil
}

// Stop terminates only the process owned by this Instance. An expired context
// prevents deleting the overlay until process termination is confirmed.
func (i *Instance) Stop(ctx context.Context)error{
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.cleaned{return nil}
	select{
	case <-i.done:
	default:
		if err:=i.cmd.Process.Kill();err!=nil && !errors.Is(err,os.ErrProcessDone){
			return fmt.Errorf("stop QEMU %s: %w",i.ID(),err)
		}
	}
	select{
	case <-i.done:
	case <-ctx.Done():return fmt.Errorf("QEMU %s not confirmed stopped: %w",i.ID(),ctx.Err())
	}
	if err:=os.RemoveAll(i.dir);err!=nil{return err}
	i.cleaned=true
	return nil
}
