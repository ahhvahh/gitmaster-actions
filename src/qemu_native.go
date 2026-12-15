package gitmasteractions

import (
	"context"
	"fmt"

	"github.com/ahhvahh/gitmaster-actions/src/qemu"
)

// QEMUInstance is a directly managed guest, independent of the legacy runtime.
type QEMUInstance = qemu.Instance

// StartNativeQEMU selects an administrator-owned profile and boots QEMU/KVM.
// This is a provisioning API, not the workflow Runtime implementation.
func StartNativeQEMU(ctx context.Context, profilesConfigPath,stateRoot,profileName string)(*QEMUInstance,error){
	catalog,err:=LoadVMProfilesConfig(profilesConfigPath)
	if err!=nil{return nil,err}
	for _,p:=range catalog.Profiles{
		if p.Name==profileName{
			return qemu.Start(ctx,stateRoot,p.ImagePath,p.VCPUs,p.MemoryMiB)
		}
	}
	return nil,fmt.Errorf("profile %q is not in the administrator catalog",profileName)
}
