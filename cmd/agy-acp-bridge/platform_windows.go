//go:build windows

package main

import (
	"os"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

func setChildProcAttr(cmd *exec.Cmd) {}

func termChildGroup(_ int) {}

func startChild(cmd *exec.Cmd) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	var assignErr error
	err = cmd.Process.WithHandle(func(handle uintptr) {
		assignErr = windows.AssignProcessToJobObject(job, windows.Handle(handle))
	})
	if err != nil || assignErr != nil {
		cmd.Process.Kill()
		cmd.Wait()
		windows.CloseHandle(job)
		if err != nil {
			return nil, err
		}
		return nil, assignErr
	}
	kill := sync.OnceFunc(func() { windows.CloseHandle(job) })
	go func() {
		// Watch the process instead of its pipes, which descendants may still have open.
		// Only a confirmed exit ends the job. If waiting fails, leave it to stop() and
		// to the bridge's own exit, which closes the handle.
		exited := false
		_ = cmd.Process.WithHandle(func(handle uintptr) {
			event, err := windows.WaitForSingleObject(windows.Handle(handle), windows.INFINITE)
			exited = err == nil && event == windows.WAIT_OBJECT_0
		})
		if exited {
			kill()
		}
	}()
	return kill, nil
}

func openPrivateHandle(p string, access uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return windows.InvalidHandle, err
	}
	h, err := windows.CreateFile(name, access|windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return windows.InvalidHandle, err
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || !privateACL(h) {
		windows.CloseHandle(h)
		return windows.InvalidHandle, os.ErrPermission
	}
	return h, nil
}

func openReadOnlyNoFollow(p string) (*os.File, error) {
	h, err := openPrivateHandle(p, windows.GENERIC_READ)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), p), nil
}

func isPrivatePath(p string, _ os.FileMode) bool {
	h, err := openPrivateHandle(p, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return true
}

func privateACL(h windows.Handle) bool {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	trusted := func(sid *windows.SID) bool {
		return sid.Equals(user.User.Sid) || sid.IsWellKnown(windows.WinLocalSystemSid) ||
			sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !trusted(owner) {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return false
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil {
			return false
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			creator := ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 && sid.IsWellKnown(windows.WinCreatorOwnerSid)
			if !trusted(sid) && !creator {
				return false
			}
		default:
			return false
		}
	}
	return true
}
