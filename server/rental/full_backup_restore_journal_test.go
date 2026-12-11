package rental

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"smallgo/server/config"
	"smallgo/server/database"
	"smallgo/server/startuphook"
)

type fullBackupSwapFixture struct {
	staging            string
	originalDB         []byte
	originalAttachment []byte
	originalContract   []byte
	originalUpload     []byte
	originalExport     []byte
	attachment         string
	contract           string
	upload             string
	exported           string
}

func newFullBackupSwapFixture(t *testing.T, validNewDB bool) *fullBackupSwapFixture {
	t.Helper()
	db, _ := setupFullBackupTestEnv(t)
	seedFullBackupFixture(t, db)
	if err := database.CloseDB(db); err != nil {
		t.Fatal(err)
	}
	originalDB, err := os.ReadFile(config.C.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(attachmentsDir(), "ledger-1", "2026", "12", "05", "deposit.png")
	contract := filepath.Join(contractsDir(), "ledger-1", "2026", "12", "05", "lease.pdf")
	originalAttachment, err := os.ReadFile(attachment)
	if err != nil {
		t.Fatal(err)
	}
	originalContract, err := os.ReadFile(contract)
	if err != nil {
		t.Fatal(err)
	}
	upload := filepath.Join(fullBackupUploadsDir(), "2026", "12", "05", "avatar.png")
	exported := filepath.Join(fullBackupExportsDir(), "export_20261205_000000.db")
	originalUpload, err := os.ReadFile(upload)
	if err != nil {
		t.Fatal(err)
	}
	originalExport, err := os.ReadFile(exported)
	if err != nil {
		t.Fatal(err)
	}
	staging, err := os.MkdirTemp(config.C.DataDir, ".fullbackup-restore-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(staging) })
	newDB := []byte("new-db")
	if validNewDB {
		newDB = originalDB
	}
	for path, content := range map[string][]byte{
		filepath.Join(staging, "database", "rental.db"):              newDB,
		filepath.Join(staging, fullBackupAttachmentsPath, "new.png"): []byte("new-attachment"),
		filepath.Join(staging, fullBackupContractsPath, "new.pdf"):   []byte("new-contract"),
		filepath.Join(staging, fullBackupUploadsPath, "new.png"):     []byte("new-upload"),
		filepath.Join(staging, fullBackupExportsPath, "new.db"):      []byte("new-export"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &fullBackupSwapFixture{
		staging:            staging,
		originalDB:         originalDB,
		originalAttachment: originalAttachment,
		originalContract:   originalContract,
		originalUpload:     originalUpload,
		originalExport:     originalExport,
		attachment:         attachment,
		contract:           contract,
		upload:             upload,
		exported:           exported,
	}
}

func (f *fullBackupSwapFixture) assertRestored(t *testing.T) {
	t.Helper()
	if got, err := os.ReadFile(config.C.DBPath); err != nil || !bytes.Equal(got, f.originalDB) {
		t.Fatalf("database was not restored: %v", err)
	}
	if got, err := os.ReadFile(f.attachment); err != nil || !bytes.Equal(got, f.originalAttachment) {
		t.Fatalf("attachment was not restored: %v", err)
	}
	if got, err := os.ReadFile(f.contract); err != nil || !bytes.Equal(got, f.originalContract) {
		t.Fatalf("contract was not restored: %v", err)
	}
	if got, err := os.ReadFile(f.upload); err != nil || !bytes.Equal(got, f.originalUpload) {
		t.Fatalf("upload was not restored: %v", err)
	}
	if got, err := os.ReadFile(f.exported); err != nil || !bytes.Equal(got, f.originalExport) {
		t.Fatalf("export was not restored: %v", err)
	}
}

func assertFullBackupRecoveryArtifactsAbsent(t *testing.T) {
	t.Helper()
	for _, path := range []string{fullBackupRestoreJournalPath(), fullBackupRestoreBlockedPath()} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("recovery artifact still exists: %s (%v)", path, err)
		}
	}
}

func TestFullBackupSwapFailureAtEveryRenameRestoresOriginalData(t *testing.T) {
	for failAt := 1; failAt <= 10; failAt++ {
		t.Run(fmt.Sprintf("rename_%d", failAt), func(t *testing.T) {
			fixture := newFullBackupSwapFixture(t, false)
			oldRename := fullBackupRename
			calls := 0
			fullBackupRename = func(oldPath, newPath string) error {
				calls++
				if calls == failAt {
					return fmt.Errorf("injected rename failure %d", failAt)
				}
				return os.Rename(oldPath, newPath)
			}
			defer func() { fullBackupRename = oldRename }()

			if err := swapFullBackupTargets(fixture.staging); err == nil || !strings.Contains(err.Error(), "injected rename failure") {
				t.Fatalf("swap error = %v, want injected rename failure %d", err, failAt)
			}
			fixture.assertRestored(t)
			assertFullBackupRecoveryArtifactsAbsent(t)
		})
	}
}

func TestFullBackupRestoreRecoversAfterProcessRestart(t *testing.T) {
	if os.Getenv("RENTAL_FULL_BACKUP_CRASH_CHILD") == "1" {
		config.C.DataDir = os.Getenv("RENTAL_FULL_BACKUP_CRASH_DATA_DIR")
		config.C.DBPath = os.Getenv("RENTAL_FULL_BACKUP_CRASH_DB_PATH")
		attachmentsDirOverride = os.Getenv("RENTAL_FULL_BACKUP_CRASH_ATTACHMENTS")
		contractsDirOverride = os.Getenv("RENTAL_FULL_BACKUP_CRASH_CONTRACTS")
		config.C.UploadDir = os.Getenv("RENTAL_FULL_BACKUP_CRASH_UPLOADS")
		exportDirOverride = os.Getenv("RENTAL_FULL_BACKUP_CRASH_EXPORTS")
		crashAt, err := strconv.Atoi(os.Getenv("RENTAL_FULL_BACKUP_CRASH_AT"))
		if err != nil {
			os.Exit(2)
		}
		calls := 0
		fullBackupRename = func(oldPath, newPath string) error {
			if err := os.Rename(oldPath, newPath); err != nil {
				return err
			}
			calls++
			if calls == crashAt {
				// 模拟进程在 rename 后、journal 更新前被直接杀死。
				os.Exit(0)
			}
			return nil
		}
		if err := swapFullBackupTargets(os.Getenv("RENTAL_FULL_BACKUP_CRASH_STAGING")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(2)
	}

	for _, crashAt := range []int{5, 10} {
		t.Run(fmt.Sprintf("after_rename_%d", crashAt), func(t *testing.T) {
			fixture := newFullBackupSwapFixture(t, false)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFullBackupRestoreRecoversAfterProcessRestart$")
			cmd.Env = append(os.Environ(),
				"RENTAL_FULL_BACKUP_CRASH_CHILD=1",
				"RENTAL_FULL_BACKUP_CRASH_DATA_DIR="+config.C.DataDir,
				"RENTAL_FULL_BACKUP_CRASH_DB_PATH="+config.C.DBPath,
				"RENTAL_FULL_BACKUP_CRASH_ATTACHMENTS="+attachmentsDir(),
				"RENTAL_FULL_BACKUP_CRASH_CONTRACTS="+contractsDir(),
				"RENTAL_FULL_BACKUP_CRASH_UPLOADS="+fullBackupUploadsDir(),
				"RENTAL_FULL_BACKUP_CRASH_EXPORTS="+fullBackupExportsDir(),
				"RENTAL_FULL_BACKUP_CRASH_STAGING="+fixture.staging,
				"RENTAL_FULL_BACKUP_CRASH_AT="+strconv.Itoa(crashAt),
			)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("crash child failed: %v\n%s", err, output)
			}
			if _, err := os.Stat(fullBackupRestoreJournalPath()); err != nil {
				t.Fatalf("crash child did not leave journal: %v", err)
			}
			if err := startuphook.Run(); err != nil {
				t.Fatalf("startup hook after restart: %v", err)
			}
			fixture.assertRestored(t)
			assertFullBackupRecoveryArtifactsAbsent(t)
		})
	}
}

func TestFullBackupRestoreCommittedJournalFinishesCleanup(t *testing.T) {
	fixture := newFullBackupSwapFixture(t, true)
	suffix := "journal-test"
	targets := []fullBackupSwapTarget{
		{Target: config.C.DBPath, Staged: filepath.Join(fixture.staging, "database", "rental.db"), Old: config.C.DBPath + ".restore-old-" + suffix, Existed: true, OldMoved: true, Installed: true},
		{Target: attachmentsDir(), Staged: filepath.Join(fixture.staging, fullBackupAttachmentsPath), Old: attachmentsDir() + ".restore-old-" + suffix, Existed: true, OldMoved: true, Installed: true},
		{Target: contractsDir(), Staged: filepath.Join(fixture.staging, fullBackupContractsPath), Old: contractsDir() + ".restore-old-" + suffix, Existed: true, OldMoved: true, Installed: true},
		{Target: fullBackupUploadsDir(), Staged: filepath.Join(fixture.staging, fullBackupUploadsPath), Old: fullBackupUploadsDir() + ".restore-old-" + suffix, Existed: true, OldMoved: true, Installed: true},
		{Target: fullBackupExportsDir(), Staged: filepath.Join(fixture.staging, fullBackupExportsPath), Old: fullBackupExportsDir() + ".restore-old-" + suffix, Existed: true, OldMoved: true, Installed: true},
	}
	for _, target := range targets {
		if err := os.Rename(target.Target, target.Old); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(target.Staged, target.Target); err != nil {
			t.Fatal(err)
		}
	}
	journal := &fullBackupRestoreJournal{
		Version:     fullBackupRestoreJournalVersion,
		Phase:       fullBackupRestorePhaseInstalled,
		DataDir:     config.C.DataDir,
		StagingRoot: fixture.staging,
		Targets:     targets,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
	if err := writeFullBackupRestoreJournal(journal); err != nil {
		t.Fatal(err)
	}
	if err := RecoverInterruptedFullBackupRestore(); err != nil {
		t.Fatalf("finalize committed restore: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(attachmentsDir(), "new.png")); err != nil || string(got) != "new-attachment" {
		t.Fatalf("committed attachment missing: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(contractsDir(), "new.pdf")); err != nil || string(got) != "new-contract" {
		t.Fatalf("committed contract missing: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(fullBackupUploadsDir(), "new.png")); err != nil || string(got) != "new-upload" {
		t.Fatalf("committed upload missing: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(fullBackupExportsDir(), "new.db")); err != nil || string(got) != "new-export" {
		t.Fatalf("committed export missing: %q, %v", got, err)
	}
	for _, target := range targets {
		if _, err := os.Stat(target.Old); !os.IsNotExist(err) {
			t.Fatalf("committed old target still exists: %s (%v)", target.Old, err)
		}
	}
	assertFullBackupRecoveryArtifactsAbsent(t)
}

func TestFullBackupRestoreCorruptJournalBlocksStartup(t *testing.T) {
	newFullBackupSwapFixture(t, false)
	if err := os.WriteFile(fullBackupRestoreJournalPath(), []byte("not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RecoverInterruptedFullBackupRestore(); err == nil || !strings.Contains(err.Error(), "日志损坏") {
		t.Fatalf("recover corrupt journal error = %v", err)
	}
	if _, err := os.Stat(fullBackupRestoreBlockedPath()); err != nil {
		t.Fatalf("corrupt journal did not persist block marker: %v", err)
	}
}

func TestFullBackupRestoreStartupHookIsRegistered(t *testing.T) {
	newFullBackupSwapFixture(t, false)
	if err := os.WriteFile(fullBackupRestoreJournalPath(), []byte("not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := startuphook.Run(); err == nil || !strings.Contains(err.Error(), "rental_full_backup_restore") || !strings.Contains(err.Error(), "日志损坏") {
		t.Fatalf("registered startup hook error = %v", err)
	}
}

func TestFullBackupRestoreLegacyOldPathsBlockStartup(t *testing.T) {
	newFullBackupSwapFixture(t, false)
	legacy := config.C.DBPath + ".restore-old-legacy"
	if err := os.WriteFile(legacy, []byte("legacy-old-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RecoverInterruptedFullBackupRestore(); err == nil || !strings.Contains(err.Error(), "历史全盘恢复现场") {
		t.Fatalf("legacy recovery error = %v", err)
	}
}
