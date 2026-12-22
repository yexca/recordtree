package mega

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// serverProgram is MEGAcmd's server. The first command starts it, and all downloads share it.
const serverProgram = "MEGAcmdServer.exe"

// runWithChildren runs a command and stops it with its children when its context ends. A job object
// keeps track of the children, so the command starts suspended and runs only once it is in the job.
func runWithChildren(command *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("create job object: %w", err)
	}
	defer windows.CloseHandle(job)
	command.SysProcAttr = &syscall.SysProcAttr{
		// In its own group, Ctrl+C reaches only RecordTree, which then stops the command itself.
		CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    true,
	}
	command.Cancel = func() error {
		err := command.Process.Kill() // The command may not be in the job yet.
		stopJob(job)
		return err
	}
	if err := command.Start(); err != nil {
		return err
	}
	if err := release(command.Process, job); err != nil {
		return errors.Join(err, command.Process.Kill(), command.Wait())
	}
	return command.Wait()
}

func exitCode(state *os.ProcessState) int64 { return int64(state.ExitCode()) }

// release puts a suspended process into a job and lets it run.
func release(process *os.Process, job windows.Handle) error {
	var assigned error
	if err := process.WithHandle(func(handle uintptr) {
		assigned = windows.AssignProcessToJobObject(job, windows.Handle(handle))
	}); err != nil {
		return err
	}
	if assigned != nil {
		return fmt.Errorf("assign process to job: %w", assigned)
	}

	threads, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("list threads: %w", err)
	}
	defer windows.CloseHandle(threads)
	resumed := false
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(threads, &entry); err == nil; err = windows.Thread32Next(threads, &entry) {
		if entry.OwnerProcessID != uint32(process.Pid) {
			continue
		}
		if err := resumeThread(entry.ThreadID); err != nil {
			return err
		}
		resumed = true
	}
	if !resumed {
		return fmt.Errorf("find thread of process %d: %w", process.Pid, err)
	}
	return nil
}

func resumeThread(id uint32) error {
	thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, id)
	if err != nil {
		return fmt.Errorf("open thread: %w", err)
	}
	defer windows.CloseHandle(thread)
	if _, err := windows.ResumeThread(thread); err != nil {
		return fmt.Errorf("resume thread: %w", err)
	}
	return nil
}

// stopJob ends the processes of a job except MEGAcmd's server. A process can start another one
// before it ends, so it looks again until nothing is left to end.
func stopJob(job windows.Handle) {
	for stopped := true; stopped; {
		stopped = false
		for _, id := range jobProcesses(job) {
			if stopProcess(uint32(id)) {
				stopped = true
			}
		}
	}
}

// jobProcesses returns the ids of the processes of a job, or as many as fit when there are more.
func jobProcesses(job windows.Handle) []uintptr {
	list := new(struct { // JOBOBJECT_BASIC_PROCESS_ID_LIST
		assigned, listed uint32
		ids              [256]uintptr
	})
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList,
		uintptr(unsafe.Pointer(list)), uint32(unsafe.Sizeof(*list)), nil)
	if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
		return nil
	}
	return list.ids[:list.listed]
}

// stopProcess ends a process and reports whether it did.
func stopProcess(id uint32) bool {
	const access = windows.PROCESS_TERMINATE | windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE
	process, err := windows.OpenProcess(access, false, id)
	if err != nil {
		return false // It has ended.
	}
	defer windows.CloseHandle(process)
	if strings.EqualFold(programName(process), serverProgram) || windows.TerminateProcess(process, 1) != nil {
		return false
	}
	windows.WaitForSingleObject(process, uint32(pipeDelay.Milliseconds()))
	return true
}

// programName returns the file name of the program that a process runs, or "" when it is unknown.
func programName(process windows.Handle) string {
	name := make([]uint16, windows.MAX_LONG_PATH)
	length := uint32(len(name))
	if err := windows.QueryFullProcessImageName(process, 0, &name[0], &length); err != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(name[:length]))
}
