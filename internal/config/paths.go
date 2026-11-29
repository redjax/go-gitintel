package config

import (
	"os"
	"path/filepath"
	"runtime"
)

const appDirName = "gitintel"

// DataDir returns the directory where gitintel keeps its workspaces, tools,
// and run manifests by default:
//
//	Linux, other Unix: $XDG_DATA_HOME/gitintel, or ~/.local/share/gitintel
//	macOS:             $XDG_DATA_HOME/gitintel, or ~/Library/Application Support/gitintel
//	Windows:           %LocalAppData%\gitintel
//
// When the user's home directory cannot be found it returns the relative
// directory ".gitintel", which is where gitintel used to keep its data.
func DataDir() string {
	if dir, ok := dataDir(runtime.GOOS, os.Getenv, os.UserHomeDir); ok {
		return dir
	}

	return ".gitintel"
}

func dataDir(goos string, getenv func(string) string, homeDir func() (string, error)) (string, bool) {
	underHome := func(elem ...string) (string, bool) {
		home, err := homeDir()
		if err != nil || home == "" {
			return "", false
		}

		return filepath.Join(append([]string{home}, elem...)...), true
	}

	if goos == "windows" {
		if base := getenv("LocalAppData"); filepath.IsAbs(base) {
			return filepath.Join(base, appDirName), true
		}

		base, ok := underHome("AppData", "Local")
		if !ok {
			return "", false
		}

		return filepath.Join(base, appDirName), true
	}

	// The XDG spec says relative values must be ignored.
	if base := getenv("XDG_DATA_HOME"); filepath.IsAbs(base) {
		return filepath.Join(base, appDirName), true
	}

	var base string
	var ok bool

	if goos == "darwin" {
		base, ok = underHome("Library", "Application Support")
	} else {
		base, ok = underHome(".local", "share")
	}
	if !ok {
		return "", false
	}

	return filepath.Join(base, appDirName), true
}
