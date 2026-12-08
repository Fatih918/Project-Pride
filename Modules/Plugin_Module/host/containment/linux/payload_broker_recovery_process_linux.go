//go:build linux

package linux

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrPayloadBrokerRecoveryProcess = errors.New("payload broker recovery process configuration or lifecycle is invalid")

type PayloadBrokerRecoveryProcessConfig struct {
	Version      int    `json:"version"`
	DatabasePath string `json:"database_path"`
	CgroupRoot   string `json:"cgroup_root"`
	HostUnit     string `json:"host_unit"`
	LockPath     string `json:"lock_path"`
}

func (c PayloadBrokerRecoveryProcessConfig) Validate() error {
	if c.Version != 1 || !validAbsoluteCleanPath(c.DatabasePath) ||
		!validAbsoluteCleanPath(c.CgroupRoot) || c.CgroupRoot == "/" ||
		!validSystemdServiceName(c.HostUnit) || !validAbsoluteCleanPath(c.LockPath) ||
		c.DatabasePath == c.LockPath || c.CgroupRoot == c.DatabasePath {
		return ErrPayloadBrokerRecoveryProcess
	}
	return nil
}

// LoadPayloadBrokerRecoveryProcessConfig accepts only a root-owned trusted
// configuration file and rejects unknown or trailing JSON fields.
func LoadPayloadBrokerRecoveryProcessConfig(path string) (PayloadBrokerRecoveryProcessConfig, error) {
	data, err := readPayloadBrokerTrustedFile(path, 0, 64*1024)
	if err != nil {
		return PayloadBrokerRecoveryProcessConfig{}, errors.Join(ErrPayloadBrokerRecoveryProcess, err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var config PayloadBrokerRecoveryProcessConfig
	if err := decoder.Decode(&config); err != nil || config.Validate() != nil {
		return PayloadBrokerRecoveryProcessConfig{}, errors.Join(ErrPayloadBrokerRecoveryProcess, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return PayloadBrokerRecoveryProcessConfig{}, ErrPayloadBrokerRecoveryProcess
	}
	return config, nil
}

// RunSystemdPayloadBrokerOwnerDeathRecovery composes the narrow no-migration
// SQLite writer, read-only binding lister, live systemd reader, shared Host
// lifecycle lock, and exact-generation cgroup remover. It is intended for a
// root-owned systemd oneshot dependency that runs before the Host service.
func RunSystemdPayloadBrokerOwnerDeathRecovery(
	ctx context.Context,
	config PayloadBrokerRecoveryProcessConfig,
	lock PayloadBrokerRecoveryLock,
) error {
	if ctx == nil || config.Validate() != nil || lock == nil || os.Geteuid() != 0 {
		return ErrPayloadBrokerRecoveryProcess
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	lockParent := config.LockPath[:strings.LastIndex(config.LockPath, "/")]
	if lockParent == "" {
		lockParent = "/"
	}
	lockParentFD, err := openPayloadBrokerTrustedDirectory(lockParent, 0)
	if err != nil {
		return errors.Join(ErrPayloadBrokerRecoveryProcess, err)
	}
	_ = unix.Close(lockParentFD)
	if err := verifyPayloadBrokerDatabaseFile(config.DatabasePath); err != nil {
		return errors.Join(ErrPayloadBrokerRecoveryProcess, err)
	}

	databaseURI := (&url.URL{Scheme: "file", Path: config.DatabasePath}).String() + "?mode=rw"
	db, err := sql.Open("sqlite", databaseURI)
	if err != nil {
		return fmt.Errorf("%w: open existing binding database: %v", ErrPayloadBrokerRecoveryProcess, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("%w: ping existing binding database: %v", ErrPayloadBrokerRecoveryProcess, err)
	}
	bindings, err := NewSQLiteCgroupBindingReader(db)
	if err != nil {
		return err
	}
	store, err := NewSQLiteCgroupBindingRecoveryStore(ctx, db)
	if err != nil {
		return err
	}
	unitReader, err := NewSystemdDBusUnitReader()
	if err != nil {
		return err
	}
	defer unitReader.Close()
	remover, err := NewSystemdPayloadBrokerGenerationRemover(unitReader, config.CgroupRoot)
	if err != nil {
		return err
	}
	recovery, err := NewPayloadBrokerOwnerDeathRecovery(lock, bindings, store, unitReader, remover, config.HostUnit)
	if err != nil {
		return err
	}
	return recovery.Recover(ctx)
}
