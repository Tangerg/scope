//go:build unix

package process

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
)

func configureGroup(command *exec.Cmd) error {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// The owner never cancels before a successful Start. One signal is enough,
	// and after the leader is reaped a second could reach a reused group.
	command.Cancel = sync.OnceValue(func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if err == nil || groupEnded(err) {
			return nil
		}
		return &os.SyscallError{Syscall: "kill process group", Err: err}
	})
	return nil
}

// Darwin answers EPERM, not ESRCH, while the last members of a group are still
// exiting. It delivers the signal whenever a member of this user is alive, so
// there EPERM leaves at most a member of another user, which no signal reaches.
func groupEnded(err error) bool {
	return errors.Is(err, syscall.ESRCH) || runtime.GOOS == "darwin" && errors.Is(err, syscall.EPERM)
}
