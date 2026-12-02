//go:build windows

package vm

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Host Compute Service API (computecore.dll), which starts Hyper-V
// utility VMs: what WSL2 and Windows containers use. Each call takes an
// operation handle and finishes asynchronously; hcsCall waits for it.
var (
	computecore             = windows.NewLazySystemDLL("computecore.dll")
	procCreateOperation     = computecore.NewProc("HcsCreateOperation")
	procCloseOperation      = computecore.NewProc("HcsCloseOperation")
	procWaitResult          = computecore.NewProc("HcsWaitForOperationResult")
	procCreateComputeSystem = computecore.NewProc("HcsCreateComputeSystem")
	procStartComputeSystem  = computecore.NewProc("HcsStartComputeSystem")
	procTerminateSystem     = computecore.NewProc("HcsTerminateComputeSystem")
	procCloseComputeSystem  = computecore.NewProc("HcsCloseComputeSystem")
	procGetProperties       = computecore.NewProc("HcsGetComputeSystemProperties")
	procGrantVmAccess       = computecore.NewProc("HcsGrantVmAccess")
)

const hcsTimeout = time.Minute

// hcsCall runs one HCS function whose argument at index opArg is the
// operation, waits for the operation and returns its result document.
func hcsCall(name string, p *windows.LazyProc, args []uintptr, opArg int) (string, error) {
	op, _, _ := procCreateOperation.Call(0, 0)
	if op == 0 {
		return "", fmt.Errorf("%s: HcsCreateOperation failed", name)
	}
	defer procCloseOperation.Call(op)
	args[opArg] = op
	if hr, _, _ := p.Call(args...); hr != 0 {
		return "", fmt.Errorf("%s: %w", name, windows.Errno(hr))
	}
	var doc *uint16
	hr, _, _ := procWaitResult.Call(op, uintptr(hcsTimeout.Milliseconds()), uintptr(unsafe.Pointer(&doc)))
	result := ""
	if doc != nil {
		result = windows.UTF16PtrToString(doc)
		_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(doc)))
	}
	if hr != 0 {
		return result, fmt.Errorf("%s: %w%s", name, windows.Errno(hr), hcsErrorDetail(result))
	}
	return result, nil
}

// hcsErrorDetail is the message in an HCS result document, if it has one.
func hcsErrorDetail(result string) string {
	var r struct{ ErrorMessage string }
	if json.Unmarshal([]byte(result), &r) == nil && r.ErrorMessage != "" {
		return ": " + r.ErrorMessage
	}
	return ""
}

func wstr(s string) uintptr { return uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(s))) }

// hcsSystem is an open compute system handle.
type hcsSystem uintptr

func hcsCreate(id string, doc any) (hcsSystem, error) {
	if err := procCreateComputeSystem.Find(); err != nil {
		return 0, fmt.Errorf("%w; is Hyper-V enabled?", err)
	}
	js, err := json.Marshal(doc)
	if err != nil {
		return 0, err
	}
	var sys uintptr
	_, err = hcsCall("HcsCreateComputeSystem", procCreateComputeSystem,
		[]uintptr{wstr(id), wstr(string(js)), 0, 0, uintptr(unsafe.Pointer(&sys))}, 2)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			err = fmt.Errorf("%w; run elevated, or as a member of Hyper-V Administrators", err)
		}
		return 0, err
	}
	return hcsSystem(sys), nil
}

// runtimeID is the VM's ID for Hyper-V sockets.
func (s hcsSystem) runtimeID() (string, error) {
	props, err := hcsCall("HcsGetComputeSystemProperties", procGetProperties,
		[]uintptr{uintptr(s), 0, wstr(`{"PropertyTypes":[]}`)}, 1)
	if err != nil {
		return "", err
	}
	var p struct{ RuntimeId string }
	if err := json.Unmarshal([]byte(props), &p); err != nil {
		return "", fmt.Errorf("compute system properties: %w", err)
	}
	return p.RuntimeId, nil
}

func (s hcsSystem) start() error {
	_, err := hcsCall("HcsStartComputeSystem", procStartComputeSystem, []uintptr{uintptr(s), 0, 0}, 1)
	return err
}

func (s hcsSystem) terminate() error {
	_, err := hcsCall("HcsTerminateComputeSystem", procTerminateSystem, []uintptr{uintptr(s), 0, 0}, 1)
	return err
}

func (s hcsSystem) close() { _, _, _ = procCloseComputeSystem.Call(uintptr(s)) }

// hcsGrantVMAccess lets the VM with the given ID (the compute system's ID)
// open path: its worker process runs as a per-VM virtual account, which has
// no access to the user's files by default.
func hcsGrantVMAccess(id, path string) error {
	if hr, _, _ := procGrantVmAccess.Call(wstr(id), wstr(path)); hr != 0 {
		return fmt.Errorf("HcsGrantVmAccess %s: %w", path, windows.Errno(hr))
	}
	return nil
}
