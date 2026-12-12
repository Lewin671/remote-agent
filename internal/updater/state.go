package updater

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func verifyStateFile(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	n, e := strconv.Atoi(strings.TrimSpace(string(b)))
	if e != nil || n != BuildPolicy().State {
		return errors.New("daemon storage generation differs from this build; follow the manual upgrade instructions")
	}
	return nil
}

// EnsureState refuses a different storage generation before any command opens
// daemon data. This is a guard, not a migration. Generation 1 marks existing
// installations at bootstrap; later generations must not adopt unmarked data.
func EnsureState(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "state-generation")
	err := verifyStateFile(path)
	if err == nil {
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	if BuildPolicy().State != 1 {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		hasOther := false
		for _, entry := range entries {
			name := entry.Name()
			if name == "state-generation" {
				return verifyStateFile(path)
			}
			if !strings.HasPrefix(name, ".state-generation-") {
				hasOther = true
			}
		}
		if hasOther {
			return errors.New("unmarked daemon data requires a manual upgrade")
		}
	}
	f, err := os.CreateTemp(dir, ".state-generation-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return err
	}
	_, err = fmt.Fprintf(f, "%d\n", BuildPolicy().State)
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	if err := os.Link(tmp, path); err != nil {
		if os.IsExist(err) {
			_ = os.Remove(tmp)
			return verifyStateFile(path)
		}
		return err
	}
	_ = os.Remove(tmp)
	return syncDir(dir)
}
