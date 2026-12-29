//go:build windows

package procgroup

import (
	"os/exec"
	"runtime"
	"sync"
	"weak"

	"golang.org/x/sys/windows"
)

// Windows records only who started a process, and Git's bash replaces
// itself for the last command of a line, so the chain taskkill /T follows
// has gaps and what is behind one outlived its command. A job object holds
// every process started from inside it, whatever became of its parent.
var (
	jobsMu sync.Mutex
	jobs   = map[weak.Pointer[exec.Cmd]]windows.Handle{}
)

func adopt(cmd *exec.Cmd) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return // killGroup falls back to taskkill
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, p)
		windows.CloseHandle(p)
	}
	if err != nil {
		windows.CloseHandle(job)
		return
	}
	key := weak.Make(cmd)
	jobsMu.Lock()
	jobs[key] = job
	jobsMu.Unlock()
	// Closing the handle ends the job, not the processes in it: a server
	// left running in the background stays, as it does on Unix.
	runtime.AddCleanup(cmd, func(key weak.Pointer[exec.Cmd]) {
		jobsMu.Lock()
		defer jobsMu.Unlock()
		windows.CloseHandle(jobs[key])
		delete(jobs, key)
	}, key)
}

// killJob ends every process in cmd's job and reports whether it could.
func killJob(cmd *exec.Cmd) bool {
	jobsMu.Lock()
	defer jobsMu.Unlock()
	job, ok := jobs[weak.Make(cmd)]
	return ok && windows.TerminateJobObject(job, 1) == nil
}
