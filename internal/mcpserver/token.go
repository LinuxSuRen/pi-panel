package mcpserver

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// TokenFile is the file name used to persist the MCP bearer token.
	TokenFile = "mcp-token"
	tokenSize = 32
)

// TokenPath returns the persisted MCP token path for dir.
func TokenPath(dir string) string {
	return filepath.Join(dir, TokenFile)
}

// ResolveToken returns the MCP bearer token. An explicit token wins and is not
// written to disk. Otherwise the token file is read, or a random token is
// created with mode 0600. The second return value is the token file path, which
// is empty when an explicit token was used.
func ResolveToken(dir, explicit string) (string, string, error) {
	explicit = strings.TrimSpace(explicit)
	if explicit != "" {
		return explicit, "", nil
	}
	path := TokenPath(dir)
	raw, err := os.ReadFile(path)
	if err == nil {
		token := strings.TrimSpace(string(raw))
		if token == "" {
			return "", path, fmt.Errorf("MCP 令牌文件 %s 为空，请删除后重启以重新生成", path)
		}
		return token, path, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", path, fmt.Errorf("读取 MCP 令牌文件 %s: %w", path, err)
	}
	token, err := generateToken()
	if err != nil {
		return "", path, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", path, fmt.Errorf("创建数据目录 %s: %w", dir, err)
	}
	if err := writeToken(path, token); err != nil {
		return "", path, err
	}
	return token, path, nil
}

func generateToken() (string, error) {
	buf := make([]byte, tokenSize)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 MCP 令牌: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func writeToken(path, token string) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".mcp-token-*.tmp")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return err
	}
	if _, err := file.WriteString(token + "\n"); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return nil
}
