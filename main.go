package main

import (
	"fmt"
	"os"

	"github.com/LinuxSuRen/pi-panel/cmd"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	err := cmd.Execute(cmd.BuildInfo{Version: version, Commit: commit, Date: date})
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}
