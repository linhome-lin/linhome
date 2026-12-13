//go:build windows

package local

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

// processQueryLimitedInformation is the least privilege needed to read a
// process's times, image, and command line.
const processQueryLimitedInformation = 0x1000

// ntStatusInfoLengthMismatch is STATUS_INFO_LENGTH_MISMATCH from NtQueryInformationProcess.
const ntStatusInfoLengthMismatch = 0xC0000004

// processCommandLineInformation is ProcessInformationClass 60 (Windows 8.1+).
const processCommandLineInformation = 60

// stillActive is STILL_ACTIVE from GetExitCodeProcess.
const stillActive = 259

var (
	kernel32DLL                   = syscall.NewLazyDLL("kernel32.dll")
	procQueryFullProcessImageName = kernel32DLL.NewProc("QueryFullProcessImageNameW")
	procGetExitCodeProcess        = kernel32DLL.NewProc("GetExitCodeProcess")
	ntdllDLL                      = syscall.NewLazyDLL("ntdll.dll")
	procNtQueryInformationProcess = ntdllDLL.NewProc("NtQueryInformationProcess")
)

// unicodeString is the UNICODE_STRING prefix returned by
// NtQueryInformationProcess(ProcessCommandLineInformation): the string bytes
// follow the structure inside the same allocation.
type unicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

// osInspector reads a live process identity through Win32/NT APIs. No WMI, no
// PowerShell child, no external dependency: the stop path must work even when
// the shell is unavailable.
func osInspector(pid int) (ProcessInfo, error) {
	if pid <= 0 {
		return ProcessInfo{}, fmt.Errorf("local: invalid process id %d", pid)
	}
	handle, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return ProcessInfo{}, fmt.Errorf("local: open process %d: %w", pid, err)
	}
	defer syscall.CloseHandle(handle)
	if !processHandleActive(handle) {
		return ProcessInfo{}, fmt.Errorf("local: process %d has exited", pid)
	}
	var creation, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return ProcessInfo{}, fmt.Errorf("local: read process %d start time: %w", pid, err)
	}
	executable, imageErr := queryImageName(handle)
	commandLine, commandErr := queryCommandLine(handle)
	if imageErr != nil && commandErr != nil {
		return ProcessInfo{}, fmt.Errorf("local: read process %d identity: image: %v; command line: %v", pid, imageErr, commandErr)
	}
	return ProcessInfo{
		PID:         pid,
		StartTime:   time.Unix(0, creation.Nanoseconds()).UTC(),
		Executable:  executable,
		CommandLine: commandLine,
	}, nil
}

// queryImageName reads the full executable path of a process handle.
func queryImageName(handle syscall.Handle) (string, error) {
	buffer := make([]uint16, 32768)
	size := uint32(len(buffer))
	result, _, callErr := procQueryFullProcessImageName.Call(
		uintptr(handle), 0, uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)),
	)
	if result == 0 {
		return "", fmt.Errorf("QueryFullProcessImageNameW: %v", callErr)
	}
	return syscall.UTF16ToString(buffer[:size]), nil
}

// queryCommandLine reads the process command line via
// NtQueryInformationProcess(ProcessCommandLineInformation).
func queryCommandLine(handle syscall.Handle) (string, error) {
	var needed uint32
	status, _, _ := procNtQueryInformationProcess.Call(
		uintptr(handle), processCommandLineInformation, 0, 0, uintptr(unsafe.Pointer(&needed)),
	)
	if uint32(status) != ntStatusInfoLengthMismatch {
		return "", fmt.Errorf("NtQueryInformationProcess probe status 0x%X", uint32(status))
	}
	if needed == 0 {
		needed = 4096
	}
	for attempt := 0; attempt < 3; attempt++ {
		buffer := make([]byte, int(needed)+32)
		var returned uint32
		status, _, _ = procNtQueryInformationProcess.Call(
			uintptr(handle), processCommandLineInformation,
			uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), uintptr(unsafe.Pointer(&returned)),
		)
		if uint32(status) == 0 {
			info := (*unicodeString)(unsafe.Pointer(&buffer[0]))
			if info.Length == 0 || info.Buffer == nil {
				return "", nil
			}
			length := int(info.Length) / 2
			return syscall.UTF16ToString(unsafe.Slice(info.Buffer, length)), nil
		}
		if uint32(status) != ntStatusInfoLengthMismatch {
			return "", fmt.Errorf("NtQueryInformationProcess status 0x%X", uint32(status))
		}
		needed = returned + 32
	}
	return "", fmt.Errorf("process command line did not fit after three attempts")
}

// processExists reports whether a PID is still alive.
func processExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(handle)
	return processHandleActive(handle)
}

// processHandleActive reports whether an opened process is still running. A
// terminated process object stays openable while any handle to it remains, so
// the exit code, not the open call, is the liveness signal.
func processHandleActive(handle syscall.Handle) bool {
	var code uint32
	result, _, _ := procGetExitCodeProcess.Call(uintptr(handle), uintptr(unsafe.Pointer(&code)))
	if result == 0 {
		return false
	}
	return code == stillActive
}

// osKillTree terminates a process tree with taskkill /T /F, falling back to a
// direct kill when taskkill is unavailable. It only runs after the PID record
// has been validated by the caller.
func osKillTree(pid int) error {
	if !processExists(pid) {
		return nil
	}
	taskkill := exec.Command("taskkill.exe", "/PID", itoa(pid), "/T", "/F")
	_ = taskkill.Run()
	if waitProcessGonePlatform(pid, 10*time.Second) {
		return nil
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("local: find process %d: %w", pid, err)
	}
	_ = process.Kill()
	if waitProcessGonePlatform(pid, 5*time.Second) {
		return nil
	}
	return fmt.Errorf("local: process %d is still running after a tree kill", pid)
}

// waitProcessGonePlatform polls the process liveness.
func waitProcessGonePlatform(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !processExists(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// configureCommandPlatform hides the sidecar console window.
func configureCommandPlatform(command *exec.Cmd) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.HideWindow = true
}
