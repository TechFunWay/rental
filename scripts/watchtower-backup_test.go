package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCreateBackupUsesApplicationAPIAndPublishesVerifiedArchive(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "db", "rental.db")
	createTestDatabase(t, dbPath, true)
	snapshotDB := createArchiveDatabase(t, t.TempDir())
	files := map[string][]byte{
		"attachments/photo.png": []byte("attachment"),
		"contracts/lease.pdf":   []byte("contract"),
	}
	name := "fullbackup_20261209_120000.zip"
	source := writeTestArchive(t, dataDir, name, snapshotDB, files, nil)

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if got := r.Header.Get("X-API-Key"); got != "test-api-key" {
			t.Errorf("X-API-Key = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"code":0,"message":"success","data":{"name":%q,"missing_files":0}}`, name)
	}))
	defer server.Close()

	cfg := testConfig(dataDir, dbPath, server.URL)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	archive, err := createBackup(context.Background(), cfg, now)
	if err != nil {
		t.Fatalf("createBackup() err = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("API calls = %d, want 1", calls.Load())
	}
	if filepath.Base(archive) != "watchtower-20261209T120000Z.zip" {
		t.Fatalf("archive name = %s", archive)
	}
	if _, err := verifyFullBackupArchiveContext(context.Background(), archive); err != nil {
		t.Fatalf("published archive invalid: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("application archive should remain in full-backups: %v", err)
	}

	hash, err := sha256File(archive)
	if err != nil {
		t.Fatal(err)
	}
	sidecar, err := os.ReadFile(archive + ".sha256")
	if err != nil {
		t.Fatal(err)
	}
	wantSidecar := hash + "  " + filepath.Base(archive) + "\n"
	if string(sidecar) != wantSidecar {
		t.Fatalf("sidecar = %q, want %q", sidecar, wantSidecar)
	}
}

func TestCreateBackupRejectsCorruptSQLiteWithoutPublishing(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "db", "rental.db")
	createTestDatabase(t, dbPath, true)
	corruptDB := filepath.Join(t.TempDir(), "corrupt.db")
	validDB := createArchiveDatabase(t, t.TempDir())
	data, err := os.ReadFile(validDB)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 64 {
		t.Fatalf("test database too small: %d", len(data))
	}
	data = data[:len(data)/2]
	if err := os.WriteFile(corruptDB, data, 0o600); err != nil {
		t.Fatal(err)
	}
	name := "fullbackup_20261209_120001.zip"
	writeTestArchive(t, dataDir, name, corruptDB, map[string][]byte{"attachments/photo.png": []byte("photo")}, nil)

	server := serveBackupName(t, name, 0)
	defer server.Close()
	cfg := testConfig(dataDir, dbPath, server.URL)
	if _, err := createBackup(context.Background(), cfg, time.Now()); err == nil || !strings.Contains(err.Error(), "integrity_check") {
		t.Fatalf("createBackup() err = %v, want integrity_check failure", err)
	}
	assertNoPublishedBackup(t, cfg.backupDir)
}

func TestCreateBackupRejectsSHA256MismatchWithoutPublishing(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "db", "rental.db")
	createTestDatabase(t, dbPath, true)
	snapshotDB := createArchiveDatabase(t, t.TempDir())
	name := "fullbackup_20261209_120002.zip"
	writeTestArchive(t, dataDir, name, snapshotDB, map[string][]byte{"attachments/photo.png": []byte("photo")}, func(manifest *fullBackupManifest) {
		for i := range manifest.Files {
			if manifest.Files[i].Path == "attachments/photo.png" {
				manifest.Files[i].SHA256 = strings.Repeat("0", 64)
			}
		}
	})

	server := serveBackupName(t, name, 0)
	defer server.Close()
	cfg := testConfig(dataDir, dbPath, server.URL)
	if _, err := createBackup(context.Background(), cfg, time.Now()); err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("createBackup() err = %v, want SHA256 failure", err)
	}
	assertNoPublishedBackup(t, cfg.backupDir)
}

func TestCreateBackupAPIFailureIsReturnedAndNothingIsPublished(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "db", "rental.db")
	createTestDatabase(t, dbPath, true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "backup failed", http.StatusInternalServerError)
	}))
	defer server.Close()

	cfg := testConfig(dataDir, dbPath, server.URL)
	if _, err := createBackup(context.Background(), cfg, time.Now()); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("createBackup() err = %v, want HTTP 500", err)
	}
	assertNoPublishedBackup(t, cfg.backupDir)
}

func TestCreateBackupTimeoutStopsBeforePublishing(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "db", "rental.db")
	createTestDatabase(t, dbPath, true)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer server.Close()

	cfg := testConfig(dataDir, dbPath, server.URL)
	cfg.timeout = 50 * time.Millisecond
	started := time.Now()
	if _, err := createBackup(context.Background(), cfg, time.Now()); err == nil {
		t.Fatal("createBackup() should time out")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
	close(release)
	assertNoPublishedBackup(t, cfg.backupDir)
}

func TestCreateBackupRequiresUsableAdminBackupCredential(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "db", "rental.db")
	createTestDatabase(t, dbPath, false)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	cfg := testConfig(dataDir, dbPath, server.URL)
	if _, err := createBackup(context.Background(), cfg, time.Now()); err == nil || !strings.Contains(err.Error(), "API Key") {
		t.Fatalf("createBackup() err = %v, want missing API Key error", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("API calls = %d, want 0", calls.Load())
	}
	assertNoPublishedBackup(t, cfg.backupDir)
}

func TestCreateBackupWithRunningWritesAndWAL(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "db", "rental.db")
	liveDB := createLiveWALDatabase(t, dbPath)
	defer liveDB.Close()

	stop := make(chan struct{})
	ready := make(chan struct{})
	writerDone := make(chan error, 1)
	go func() {
		var writeErr error
		defer func() { writerDone <- writeErr }()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := liveDB.Exec("INSERT INTO items(value) VALUES (?)", i); err != nil {
				writeErr = err
				return
			}
			if i == 0 {
				close(ready)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	<-ready

	name := "fullbackup_20261209_120003.zip"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		snapshotPath := filepath.Join(t.TempDir(), "snapshot.db")
		if _, err := liveDB.Exec("VACUUM INTO ?", snapshotPath); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeTestArchive(t, dataDir, name, snapshotPath, map[string][]byte{"attachments/photo.png": []byte("wal-photo")}, nil)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"code":0,"message":"success","data":{"name":%q,"missing_files":0}}`, name)
	}))
	defer server.Close()

	cfg := testConfig(dataDir, dbPath, server.URL)
	archive, err := createBackup(context.Background(), cfg, time.Now())
	close(stop)
	if writeErr := <-writerDone; writeErr != nil {
		t.Fatalf("writer failed: %v", writeErr)
	}
	if err != nil {
		t.Fatalf("createBackup() err = %v", err)
	}
	if _, err := verifyFullBackupArchiveContext(context.Background(), archive); err != nil {
		t.Fatalf("WAL archive invalid: %v", err)
	}

	reader, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var dbEntry *zip.File
	for _, file := range reader.File {
		if file.Name == fullBackupDatabase {
			dbEntry = file
			break
		}
	}
	if dbEntry == nil {
		t.Fatal("archive missing database")
	}
	extracted, err := extractZipEntry(dbEntry, filepath.Dir(archive))
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(extracted)
	snapshot, err := openSQLiteReadOnly(context.Background(), extracted)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var snapshotCount int
	if err := snapshot.QueryRow("SELECT count(*) FROM items").Scan(&snapshotCount); err != nil {
		t.Fatal(err)
	}
	if snapshotCount < 1 {
		t.Fatalf("snapshot count = %d, want at least 1", snapshotCount)
	}
	var liveCount int
	if err := liveDB.QueryRow("SELECT count(*) FROM items").Scan(&liveCount); err != nil {
		t.Fatal(err)
	}
	if liveCount <= snapshotCount {
		t.Fatalf("live count = %d, snapshot count = %d; writer did not continue", liveCount, snapshotCount)
	}
}

func TestLoadConfigTimeoutAndPortOverride(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "db", "rental.db")
	createTestDatabase(t, dbPath, true)
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("DB_PATH", dbPath)
	t.Setenv("BACKUP_DIR", filepath.Join(dataDir, "custom-backups"))
	t.Setenv("PORT", "9999")
	t.Setenv("WATCHTOWER_BACKUP_API_URL", "")
	t.Setenv("WATCHTOWER_BACKUP_TIMEOUT", "45m")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.timeout != 45*time.Minute {
		t.Fatalf("timeout = %v, want 45m", cfg.timeout)
	}
	if cfg.apiURL != "http://127.0.0.1:9999/api/rental/backups/full" {
		t.Fatalf("apiURL = %s", cfg.apiURL)
	}
}

func TestValidateArchivePathRejectsTraversalAndUnknownRoots(t *testing.T) {
	for _, name := range []string{"../escape", "/absolute", "database/../rental.db", "other/file", `attachments\file`} {
		if err := validateArchivePath(name); err == nil {
			t.Errorf("validateArchivePath(%q) should fail", name)
		}
	}
	for _, name := range []string{"manifest.json", "database/rental.db", "attachments/photo.png", "contracts/lease.pdf", "uploads/a.bin", "exports/a.csv"} {
		if err := validateArchivePath(name); err != nil {
			t.Errorf("validateArchivePath(%q) err = %v", name, err)
		}
	}
}

func testConfig(dataDir, dbPath, apiURL string) backupConfig {
	return backupConfig{
		dataDir:   dataDir,
		backupDir: filepath.Join(dataDir, "backups"),
		dbPath:    dbPath,
		apiURL:    apiURL,
		timeout:   5 * time.Second,
	}
}

func serveBackupName(t *testing.T, name string, missingFiles int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"code":0,"message":"success","data":{"name":%q,"missing_files":%d}}`, name, missingFiles)
	}))
}

func createTestDatabase(t *testing.T, dbPath string, withAdmin bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT, role TEXT, status INTEGER, api_key TEXT, is_super INTEGER, admin_perms TEXT)`); err != nil {
		t.Fatal(err)
	}
	if withAdmin {
		if _, err := db.Exec(`INSERT INTO users(id, username, role, status, api_key, is_super, admin_perms) VALUES (1, ?, ?, 1, ?, 1, ?)`, "admin", "admin", "test-api-key", `["backup"]`); err != nil {
			t.Fatal(err)
		}
	}
}

func createArchiveDatabase(t *testing.T, dir string) string {
	t.Helper()
	dbPath := filepath.Join(dir, "archive.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, value INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO items(value) VALUES (42)`); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func createLiveWALDatabase(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA busy_timeout=5000"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT, role TEXT, status INTEGER, api_key TEXT, is_super INTEGER, admin_perms TEXT)`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users(id, username, role, status, api_key, is_super, admin_perms) VALUES (1, ?, ?, 1, ?, 1, ?)`, "admin", "admin", "test-api-key", `["backup"]`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY AUTOINCREMENT, value INTEGER)`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

func writeTestArchive(t *testing.T, dataDir, name, dbPath string, files map[string][]byte, mutate func(*fullBackupManifest)) string {
	t.Helper()
	archiveDir := filepath.Join(dataDir, fullBackupDirName)
	if err := os.MkdirAll(archiveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(archiveDir, name)
	out, err := os.OpenFile(archivePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)

	manifest := fullBackupManifest{
		Format:        "rental-full-backup",
		FormatVersion: 2,
		CreatedAt:     time.Now().UTC(),
		App:           fullBackupAppInfo{Name: "rental", Version: "test"},
		Database: fullBackupDatabaseInfo{
			Path:           fullBackupDatabase,
			IntegrityCheck: "ok",
		},
	}

	dbData, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	dbInfo := addTestZipEntry(t, zw, fullBackupDatabase, dbData, zip.Deflate)
	manifest.Database.Size = dbInfo.Size
	manifest.Database.SHA256 = dbInfo.SHA256
	manifest.Files = append(manifest.Files, dbInfo)

	names := make([]string, 0, len(files))
	for path := range files {
		names = append(names, path)
	}
	sort.Strings(names)
	for _, path := range names {
		manifest.Files = append(manifest.Files, addTestZipEntry(t, zw, path, files[path], zip.Store))
	}
	if mutate != nil {
		mutate(&manifest)
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestHeader := &zip.FileHeader{Name: fullBackupManifestPath, Method: zip.Deflate}
	manifestHeader.SetMode(0o600)
	manifestWriter, err := zw.CreateHeader(manifestHeader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manifestWriter.Write(manifestData); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return archivePath
}

func addTestZipEntry(t *testing.T, zw *zip.Writer, name string, data []byte, method uint16) fullBackupFileInfo {
	t.Helper()
	header := &zip.FileHeader{Name: name, Method: method}
	header.SetMode(0o600)
	writer, err := zw.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(data); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return fullBackupFileInfo{Path: name, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
}

func assertNoPublishedBackup(t *testing.T, backupDir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(backupDir, "watchtower-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("unexpected published backups: %v", matches)
	}
	matches, err = filepath.Glob(filepath.Join(backupDir, ".watchtower-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("unexpected temporary backups: %v", matches)
	}
}

func TestCreateBackupContextCancellationIsFailure(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "db", "rental.db")
	createTestDatabase(t, dbPath, true)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer server.Close()
	cfg := testConfig(dataDir, dbPath, server.URL)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := createBackup(ctx, cfg, time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatalf("createBackup() err = %v, want context.Canceled", err)
	}
	close(release)
	assertNoPublishedBackup(t, cfg.backupDir)
}
