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
		Short:         "树莓派设备管理面板",
		Long:          "pi-panel 是一个自托管的树莓派设备管理面板。当前支持 GPIO 输出控制、DS18B20 读数传感器、CPU/内存/磁盘监控、定时任务、高温保护、MCP 控制与可选的 SSO 登录。",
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
