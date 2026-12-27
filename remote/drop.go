package remote

import "os/exec"

// Drop cuts the shared connection as a network failure would. The next use
// reconnects. It exists for tests and for a future "reconnect" action.
func (s *SSH) Drop() {
	_ = exec.Command("ssh", s.options("-O", "exit", "--", s.host)...).Run()
}
