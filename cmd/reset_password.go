package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/LinuxSuRen/pi-panel/internal/auth"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/spf13/cobra"
)

func newResetPasswordCmd() *cobra.Command {
	var dataDir string
	cmd := &cobra.Command{
		Use:   "reset-password",
		Short: "重置管理员密码",
		Long:  "为已初始化的管理员生成新的随机密码，并写回数据目录。重置后请重启服务，使现有登录会话失效。",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := store.Open(dataDir)
			if err != nil {
				return err
			}
			if _, ok := st.Admin(); !ok {
				return errors.New("管理员尚未初始化，请先启动一次 pi-panel serve")
			}
			password, err := auth.GeneratePassword()
			if err != nil {
				return fmt.Errorf("生成新密码: %w", err)
			}
			hash, err := auth.HashPassword(password)
			if err != nil {
				return fmt.Errorf("计算密码哈希: %w", err)
			}
			if err := st.SetAdminPassword(hash, true); err != nil {
				return err
			}
			path, err := auth.WriteInitialPasswordFile(dataDir, password)
			if err != nil {
				printAdminBlock("管理员密码已重置", password, auth.InitialPasswordPath(dataDir))
				return fmt.Errorf("密码已重置，但密码文件写入失败: %w", err)
			}
			printAdminBlock("管理员密码已重置", password, path)
			fmt.Fprintln(os.Stdout, "请重启 pi-panel 服务，使已有登录会话失效。")
			return nil
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", "./data", "数据目录")
	return cmd
}
