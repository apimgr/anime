//go:build !windows

package privilege

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

const serviceUser = "anime"

var reservedIDs = map[int]bool{65534: true, 999: true, 998: true, 997: true, 996: true, 995: true, 994: true, 993: true, 992: true, 991: true, 990: true, 989: true, 988: true, 987: true, 986: true, 985: true, 984: true, 983: true, 982: true, 981: true, 980: true, 101: true, 102: true, 103: true, 104: true, 105: true, 106: true, 107: true, 108: true, 109: true, 110: true, 170: true, 171: true, 172: true, 173: true, 174: true, 175: true, 176: true, 177: true, 178: true, 179: true}

type serviceAccountMarker struct {
	UID int `json:"uid"`
	GID int `json:"gid"`
}

// EnsureServiceAccount creates the fixed system account when it is absent.
func EnsureServiceAccount(dataDir string) (int, int, error) {
	if account, err := user.Lookup(serviceUser); err == nil {
		uid, uidErr := strconv.Atoi(account.Uid)
		gid, gidErr := strconv.Atoi(account.Gid)
		if uidErr != nil || gidErr != nil {
			return 0, 0, fmt.Errorf("invalid service account identifiers")
		}
		if uid != gid {
			return 0, 0, fmt.Errorf("service account %q has mismatched UID/GID %d/%d", serviceUser, uid, gid)
		}
		return uid, gid, nil
	}
	id, err := findAvailableID()
	if err != nil {
		return 0, 0, err
	}
	if err := prepareAccountMarkerParent(dataDir); err != nil {
		return 0, 0, err
	}
	if err := createAccount(id, dataDir); err != nil {
		return 0, 0, err
	}
	if err := writeServiceAccountMarker(dataDir, id, id); err != nil {
		_ = removeCreatedAccount()
		return 0, 0, fmt.Errorf("record service account provenance: %w", err)
	}
	return id, id, nil
}

func findAvailableID() (int, error) {
	limit := 899
	if runtime.GOOS == "darwin" {
		limit = 399
	}
	for id := limit; id >= 200; id-- {
		if reservedIDs[id] {
			continue
		}
		if _, err := user.LookupId(strconv.Itoa(id)); err == nil {
			continue
		}
		if _, err := user.LookupGroupId(strconv.Itoa(id)); err == nil {
			continue
		}
		return id, nil
	}
	return 0, fmt.Errorf("no free service UID/GID in safe range")
}

func createAccount(id int, dataDir string) error {
	idText := strconv.Itoa(id)
	switch runtime.GOOS {
	case "linux":
		_, groupaddErr := exec.LookPath("groupadd")
		_, useraddErr := exec.LookPath("useradd")
		if groupaddErr == nil && useraddErr == nil {
			if output, err := exec.Command("groupadd", "--system", "--gid", idText, serviceUser).CombinedOutput(); err != nil {
				return fmt.Errorf("create service group: %w: %s", err, strings.TrimSpace(string(output)))
			}
			if output, err := exec.Command("useradd", "--system", "--uid", idText, "--gid", idText, "--home-dir", dataDir, "--no-create-home", "--shell", "/sbin/nologin", "--comment", "anime service account", serviceUser).CombinedOutput(); err != nil {
				return fmt.Errorf("create service user: %w: %s", err, strings.TrimSpace(string(output)))
			}
			return nil
		}
		if output, err := exec.Command("addgroup", "-S", "-g", idText, serviceUser).CombinedOutput(); err != nil {
			return fmt.Errorf("create BusyBox service group: %w: %s", err, strings.TrimSpace(string(output)))
		}
		if output, err := exec.Command("adduser", "-S", "-D", "-H", "-u", idText, "-G", serviceUser, "-h", dataDir, "-s", "/sbin/nologin", "-g", "anime service account", serviceUser).CombinedOutput(); err != nil {
			return fmt.Errorf("create BusyBox service user: %w: %s", err, strings.TrimSpace(string(output)))
		}
	case "darwin":
		commands := [][]string{{"dscl", ".", "-create", "/Groups/anime"}, {"dscl", ".", "-create", "/Groups/anime", "PrimaryGroupID", idText}, {"dscl", ".", "-create", "/Groups/anime", "Password", "*"}, {"dscl", ".", "-create", "/Users/anime"}, {"dscl", ".", "-create", "/Users/anime", "UniqueID", idText}, {"dscl", ".", "-create", "/Users/anime", "PrimaryGroupID", idText}, {"dscl", ".", "-create", "/Users/anime", "UserShell", "/usr/bin/false"}, {"dscl", ".", "-create", "/Users/anime", "NFSHomeDirectory", dataDir}, {"dscl", ".", "-create", "/Users/anime", "RealName", "anime service account"}}
		for _, args := range commands {
			if output, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
				return fmt.Errorf("create macOS service account: %w: %s", err, strings.TrimSpace(string(output)))
			}
		}
	case "freebsd", "openbsd", "netbsd":
		if output, err := exec.Command("pw", "groupadd", serviceUser, "-g", idText).CombinedOutput(); err != nil {
			return fmt.Errorf("create BSD service group: %w: %s", err, strings.TrimSpace(string(output)))
		}
		if output, err := exec.Command("pw", "useradd", serviceUser, "-u", idText, "-g", idText, "-d", dataDir, "-s", "/usr/sbin/nologin", "-c", "anime service account", "-M", "false").CombinedOutput(); err != nil {
			return fmt.Errorf("create BSD service user: %w: %s", err, strings.TrimSpace(string(output)))
		}
	default:
		return fmt.Errorf("dedicated service accounts are unsupported on %s", runtime.GOOS)
	}
	return nil
}

// ChownTree assigns a runtime directory and its existing contents to the service account.
func ChownTree(path string, uid, gid int) error {
	if path == "" {
		return nil
	}
	rootInfo, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect service directory %q: %w", path, err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return fmt.Errorf("service directory %q must be a real directory", path)
	}
	return filepath.Walk(path, func(current string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := os.Lchown(current, uid, gid); err != nil {
			return fmt.Errorf("set service ownership on %q: %w", current, err)
		}
		return nil
	})
}

// Drop permanently changes the process identity to the dedicated service account.
func Drop(uid, gid int, dataDir string) error {
	if err := syscall.Setgroups([]int{gid}); err != nil {
		return fmt.Errorf("set service supplementary groups: %w", err)
	}
	if err := syscall.Setgid(gid); err != nil {
		return fmt.Errorf("set service group: %w", err)
	}
	if err := syscall.Setuid(uid); err != nil {
		return fmt.Errorf("set service user: %w", err)
	}
	if os.Getuid() == 0 {
		return fmt.Errorf("privilege drop failed: process remains root")
	}
	if err := os.Setenv("HOME", dataDir); err != nil {
		return fmt.Errorf("set service home: %w", err)
	}
	return nil
}

// ServiceAccountWasCreated reports whether the protected marker records the
// current anime account as an identity created by this application.
func ServiceAccountWasCreated(dataDir string) bool {
	marker, err := readServiceAccountMarker(dataDir)
	if err != nil {
		return false
	}
	account, err := user.Lookup(serviceUser)
	if err != nil {
		return false
	}
	uid, uidErr := strconv.Atoi(account.Uid)
	gid, gidErr := strconv.Atoi(account.Gid)
	return uidErr == nil && gidErr == nil && uid == marker.UID && gid == marker.GID
}

// RemoveServiceAccount removes only the matching system identity created by
// this application; a pre-existing anime account is always preserved.
func RemoveServiceAccount(dataDir string) error {
	if !ServiceAccountWasCreated(dataDir) {
		return nil
	}
	switch runtime.GOOS {
	case "linux":
		commands, err := linuxAccountRemovalCommands(exec.LookPath)
		if err != nil {
			return err
		}
		if err := exec.Command(commands[0][0], commands[0][1:]...).Run(); err != nil {
			return fmt.Errorf("remove service user: %w", err)
		}
		if err := removeLinuxServiceGroup(commands[1]); err != nil {
			return fmt.Errorf("remove service group: %w", err)
		}
	case "darwin":
		if err := exec.Command("dscl", ".", "-delete", "/Users/"+serviceUser).Run(); err != nil {
			return fmt.Errorf("remove macOS service user: %w", err)
		}
		if err := exec.Command("dscl", ".", "-delete", "/Groups/"+serviceUser).Run(); err != nil {
			return fmt.Errorf("remove macOS service group: %w", err)
		}
	case "freebsd", "openbsd", "netbsd":
		if err := exec.Command("pw", "userdel", serviceUser, "-r").Run(); err != nil {
			return fmt.Errorf("remove BSD service user: %w", err)
		}
		if err := exec.Command("pw", "groupdel", serviceUser).Run(); err != nil {
			return fmt.Errorf("remove BSD service group: %w", err)
		}
	}
	if err := os.Remove(serviceAccountMarkerPath(dataDir)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove service account provenance marker: %w", err)
	}
	return nil
}

func serviceAccountMarkerPath(dataDir string) string {
	return filepath.Join(filepath.Dir(filepath.Clean(dataDir)), "."+filepath.Base(filepath.Clean(dataDir))+".service-account-created")
}

func prepareAccountMarkerParent(dataDir string) error {
	parent := filepath.Dir(filepath.Clean(dataDir))
	if err := os.MkdirAll(parent, 0755); err != nil {
		return fmt.Errorf("prepare service account provenance directory: %w", err)
	}
	info, err := os.Stat(parent)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return fmt.Errorf("service account provenance directory must be root-owned and not group/world writable")
	}
	return nil
}

func writeServiceAccountMarker(dataDir string, uid, gid int) error {
	contents, err := json.Marshal(serviceAccountMarker{UID: uid, GID: gid})
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(serviceAccountMarkerPath(dataDir)), ".service-account-*")
	if err != nil {
		return err
	}
	staged := file.Name()
	defer func() { _ = os.Remove(staged) }()
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(append(contents, '\n')); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(staged, serviceAccountMarkerPath(dataDir)); err != nil {
		return err
	}
	return nil
}

func readServiceAccountMarker(dataDir string) (serviceAccountMarker, error) {
	var marker serviceAccountMarker
	contents, err := os.ReadFile(serviceAccountMarkerPath(dataDir))
	if err != nil {
		return marker, err
	}
	info, err := os.Stat(serviceAccountMarkerPath(dataDir))
	if err != nil {
		return marker, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || info.Mode().Perm() != 0600 {
		return marker, fmt.Errorf("service account marker is not root-owned mode 0600")
	}
	if err := json.Unmarshal(contents, &marker); err != nil {
		return marker, err
	}
	return marker, nil
}

func removeCreatedAccount() error {
	switch runtime.GOOS {
	case "linux":
		commands, err := linuxAccountRemovalCommands(exec.LookPath)
		if err != nil {
			return err
		}
		if err := exec.Command(commands[0][0], commands[0][1:]...).Run(); err != nil {
			return err
		}
		return removeLinuxServiceGroup(commands[1])
	case "darwin":
		if err := exec.Command("dscl", ".", "-delete", "/Users/"+serviceUser).Run(); err != nil {
			return err
		}
		return exec.Command("dscl", ".", "-delete", "/Groups/"+serviceUser).Run()
	case "freebsd", "openbsd", "netbsd":
		if err := exec.Command("pw", "userdel", serviceUser).Run(); err != nil {
			return err
		}
		return exec.Command("pw", "groupdel", serviceUser).Run()
	default:
		return nil
	}
}

func linuxAccountRemovalCommands(lookPath func(string) (string, error)) ([][]string, error) {
	if _, userdelErr := lookPath("userdel"); userdelErr == nil {
		if _, groupdelErr := lookPath("groupdel"); groupdelErr == nil {
			return [][]string{{"userdel", serviceUser}, {"groupdel", serviceUser}}, nil
		}
	}
	if _, deluserErr := lookPath("deluser"); deluserErr == nil {
		if _, delgroupErr := lookPath("delgroup"); delgroupErr == nil {
			return [][]string{{"deluser", serviceUser}, {"delgroup", serviceUser}}, nil
		}
	}
	return nil, fmt.Errorf("remove service account: neither userdel/groupdel nor deluser/delgroup is available")
}

func removeLinuxServiceGroup(command []string) error {
	if _, err := user.LookupGroup(serviceUser); err != nil {
		var unknown user.UnknownGroupError
		if errors.As(err, &unknown) {
			return nil
		}
		return err
	}
	if err := exec.Command(command[0], command[1:]...).Run(); err != nil {
		if _, lookupErr := user.LookupGroup(serviceUser); lookupErr != nil {
			var unknown user.UnknownGroupError
			if errors.As(lookupErr, &unknown) {
				return nil
			}
		}
		return err
	}
	return nil
}
