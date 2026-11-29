// Package cmd implements the pi-panel command line interface.
package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

// BuildInfo is injected at build time.
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

// Execute runs the command tree.
func Execute(info BuildInfo) error {
	return newRootCmd(info).Execute()
}

func newRootCmd(info BuildInfo) *cobra.Command {
	root := &cobra.Command{
		Use:           "pi-panel",
		Short:         "树莓派 GPIO 管理面板",
		Long:          "pi-panel 是一个自托管的树莓派管理面板。当前阶段支持设置 GPIO 高低电平，并为每个引脚设置易读的别名。",
		Version:       fmt.Sprintf("%s (%s, %s)", info.Version, info.Commit, info.Date),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("pi-panel {{.Version}}\n")
	root.AddCommand(
		newServeCmd(info),
		newVersionCmd(info),
		newResetPasswordCmd(),
	)
	return root
}
