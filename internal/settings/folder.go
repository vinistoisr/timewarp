package settings

import (
	"os"
	"path/filepath"
	"strings"
)

// folderFile holds the data folder chosen on this PC. It is per PC because the
// same OneDrive folder can have a different path on each one.
func folderFile() (string, error) {
	dir, err := os.UserCacheDir() // %LOCALAPPDATA%
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Timewarp", "folder.txt"), nil
}

// RememberFolder saves the data folder to use when -dbpath is not given.
func RememberFolder(dbpath string) error {
	p, err := folderFile()
	if err != nil {
		return err
	}
	if dbpath, err = filepath.Abs(dbpath); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(dbpath+"\r\n"), 0o644)
}

// RememberedFolder returns the saved data folder, or "" if none was saved or
// it no longer exists.
func RememberedFolder() string {
	p, err := folderFile()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	dir := strings.TrimSpace(string(data))
	if st, err := os.Stat(dir); dir == "" || err != nil || !st.IsDir() {
		return ""
	}
	return dir
}
