//go:build windows

package orchestrator

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
	errorLockViolation      = syscall.Errno(33)
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32.NewProc("LockFileEx")
	procUnlockFileEx = kernel32.NewProc("UnlockFileEx")
)

// lockState retains the OVERLAPPED structure for the lifetime of the lock so
// it remains valid until UnlockFileEx completes.
type lockState struct {
	overlapped syscall.Overlapped
}

func openLockFile(path string, create bool) (*os.File, error) {
	namep, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	disposition := uint32(syscall.OPEN_EXISTING)
	if create {
		disposition = syscall.OPEN_ALWAYS
	}
	h, err := syscall.CreateFile(
		namep,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil,
		disposition,
		syscall.FILE_ATTRIBUTE_NORMAL|syscall.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		return nil, errors.Join(syscall.EINVAL, syscall.CloseHandle(h))
	}
	return f, nil
}

func lockFile(f *os.File, state *lockState) error {
	r1, _, err := procLockFileEx.Call(
		f.Fd(),
		uintptr(lockfileExclusiveLock|lockfileFailImmediately),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&state.overlapped)),
	)
	if r1 == 0 {
		if errors.Is(err, errorLockViolation) {
			return errLockUnavailable
		}
		if err == nil {
			return syscall.EINVAL
		}
		return err
	}
	return nil
}

func unlockFile(f *os.File, state *lockState) error {
	r1, _, err := procUnlockFileEx.Call(
		f.Fd(),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&state.overlapped)),
	)
	if r1 == 0 {
		if err == nil {
			return syscall.EINVAL
		}
		return err
	}
	return nil
}
