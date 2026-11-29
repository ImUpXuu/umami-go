package main

import (
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"time"
)

var errFrontendExited = errors.New("frontend exited before becoming ready")

// startFrontend launches the Next standalone server as a child process and
// waits until it answers on its loopback port. The container image runs this
// way (a single PID namespace, no supervisor) so the two processes share the
// image's TZ — the session salt's period start is computed in the process time
// zone, and a mismatch would mint different session ids on each side.
func startFrontend(root, port string) (*exec.Cmd, error) {
	cmd := exec.Command("node", "server.js")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PORT="+port, "HOSTNAME=127.0.0.1", "NODE_ENV=production")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://127.0.0.1:" + port + "/login")
		if err == nil {
			resp.Body.Close()
			return cmd, nil
		}
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			return cmd, errFrontendExited
		}
		time.Sleep(500 * time.Millisecond)
	}
	log.Printf("frontend did not become ready within 60s; continuing")
	return cmd, nil
}
