// Package assetbackup exports a consistent PostgreSQL snapshot and its private
// asset objects. A renewable store-wide pin prevents garbage collection from
// racing the exported snapshot. Credentials never enter the backup manifest.
package assetbackup

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/assetstore"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

const pinTTL = 5 * time.Minute

var ErrInvalid = errors.New("invalid or incomplete asset backup")

type Entry struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
type Header struct {
	Version   int       `json:"version"`
	StoreID   string    `json:"store_id"`
	CreatedAt time.Time `json:"created_at"`
}
type Summary struct {
	Header
	Objects        int64     `json:"objects"`
	Bytes          int64     `json:"bytes"`
	DatabaseSHA256 string    `json:"database_sha256"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	FinishedAt     time.Time `json:"finished_at"`
}

// Dump must use the supplied exported PostgreSQL snapshot while Create keeps
// its transaction open. The destination already exists with mode 0600.
type Dump func(ctx context.Context, snapshot, destination string) error

func Create(ctx context.Context, pool *pgxpool.Pool, store *assetstore.Store, directory string, dump Dump) (Summary, error) {
	var summary Summary
	if store == nil || pool == nil || dump == nil {
		return summary, ErrInvalid
	}
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return summary, err
	}
	if err = os.Mkdir(absolute, 0700); err != nil {
		return summary, err
	}
	root, err := os.OpenRoot(absolute)
	if err != nil {
		return summary, err
	}
	defer root.Close()
	if err = root.Mkdir("objects", 0700); err != nil {
		return summary, err
	}
	operation, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	release, checkPin, err := pin(operation, pool, store.ID(), cancel)
	if err != nil {
		return summary, err
	}
	defer release()
	tx, err := pool.BeginTx(operation, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return summary, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var snapshot string
	if err = tx.QueryRow(operation, "SELECT pg_export_snapshot()").Scan(&snapshot); err != nil {
		return summary, err
	}
	var otherStores bool
	if err = tx.QueryRow(operation, "SELECT EXISTS (SELECT 1 FROM asset_object_receipt WHERE deleted_at IS NULL AND store_id<>$1)", store.ID()).Scan(&otherStores); err != nil {
		return summary, err
	}
	if otherStores {
		return summary, errors.New("database contains asset receipts from another storage identity; a single-store backup cannot recover all assets")
	}
	summary.Header = Header{Version: 1, StoreID: store.ID(), CreatedAt: time.Now().UTC()}
	dumpFile, err := root.OpenFile("database.dump", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return summary, err
	}
	if err = dumpFile.Close(); err != nil {
		return summary, err
	}
	if err = dump(operation, snapshot, filepath.Join(absolute, "database.dump")); err != nil {
		return summary, err
	}

	manifest, err := root.OpenFile("manifest.jsonl", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return summary, err
	}
	defer manifest.Close()
	encoder := json.NewEncoder(manifest)
	if err = encoder.Encode(summary.Header); err != nil {
		return summary, err
	}
	q := db.New(tx)
	var after pgtype.UUID
	for {
		objects, err := q.ListAssetBackupObjects(operation, db.ListAssetBackupObjectsParams{StoreID: store.ID(), AfterID: after})
		if err != nil {
			return summary, err
		}
		for _, object := range objects {
			if err = operation.Err(); err != nil {
				return summary, context.Cause(operation)
			}
			entry := Entry{ID: object.ID.String(), Key: object.ObjectKey, Size: object.SizeBytes, SHA256: object.Sha256}
			if !validEntry(entry) {
				return summary, ErrInvalid
			}
			reader, err := store.Open(operation, entry.Key, nil)
			if err != nil {
				return summary, fmt.Errorf("read asset receipt %s: %w", entry.ID, err)
			}
			file, err := root.OpenFile("objects/"+entry.ID, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				reader.Close()
				return summary, err
			}
			digest, n, copyErr := copyDigest(file, io.LimitReader(reader, entry.Size+1))
			closeErr := reader.Close()
			syncErr := file.Sync()
			fileErr := file.Close()
			if copyErr != nil {
				return summary, copyErr
			}
			if closeErr != nil {
				return summary, closeErr
			}
			if syncErr != nil {
				return summary, syncErr
			}
			if fileErr != nil {
				return summary, fileErr
			}
			if n != entry.Size || digest != entry.SHA256 {
				return summary, assetstore.ErrIntegrity
			}
			if err = encoder.Encode(entry); err != nil {
				return summary, err
			}
			summary.Objects++
			summary.Bytes += entry.Size
			after = object.ID
		}
		if len(objects) < 100 {
			break
		}
	}
	if err = manifest.Sync(); err != nil {
		return summary, err
	}
	if err = manifest.Close(); err != nil {
		return summary, err
	}
	if err = tx.Commit(operation); err != nil {
		return summary, err
	}
	summary.DatabaseSHA256, _, err = digestFile(root, "database.dump")
	if err != nil {
		return summary, err
	}
	summary.ManifestSHA256, _, err = digestFile(root, "manifest.jsonl")
	if err != nil {
		return summary, err
	}
	if err = operation.Err(); err != nil {
		return summary, context.Cause(operation)
	}
	if err = checkPin(); err != nil {
		return summary, err
	}
	for _, name := range []string{"database.dump", "objects", "."} {
		if err = syncPath(root, name); err != nil {
			return summary, err
		}
	}
	summary.FinishedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return summary, err
	}
	complete, err := root.OpenFile("complete.json", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return summary, err
	}
	_, err = complete.Write(append(raw, '\n'))
	if err == nil {
		err = complete.Sync()
	}
	closeErr := complete.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = syncPath(root, ".")
	}
	return summary, err
}
func pin(ctx context.Context, pool *pgxpool.Pool, storeID string, cancel context.CancelCauseFunc) (func(), func() error, error) {
	q := db.New(pool)
	id := dbid.NewV7()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	locked := db.New(tx)
	if err = locked.LockAssetStorageMaintenance(ctx, storeID); err != nil {
		return nil, nil, err
	}
	if err = locked.CreateAssetBackupPin(ctx, db.CreateAssetBackupPinParams{ID: id, StoreID: storeID, LeaseUntil: timestamp(time.Now().Add(pinTTL))}); err != nil {
		return nil, nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	stop := make(chan struct{})
	finished := make(chan struct{})
	var once sync.Once
	release := func() {
		once.Do(func() {
			close(stop)
			<-finished
			cleanup, c := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer c()
			_ = q.DeleteAssetBackupPin(cleanup, id)
		})
	}
	go func() {
		defer close(finished)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				renewal, c := context.WithTimeout(ctx, 10*time.Second)
				_, e := q.RenewAssetBackupPin(renewal, db.RenewAssetBackupPinParams{ID: id, LeaseUntil: timestamp(time.Now().Add(pinTTL))})
				c()
				if e != nil {
					cancel(fmt.Errorf("asset backup lease lost: %w", e))
					return
				}
			}
		}
	}()
	// Claims started before the pin retain their IO lease. Wait for them before
	// establishing the DB snapshot; claims after the pin cannot begin.
	for {
		count, e := q.CountAssetCleanupLeases(ctx, storeID)
		if e != nil {
			release()
			return nil, nil, e
		}
		if count == 0 {
			break
		}
		select {
		case <-ctx.Done():
			release()
			return nil, nil, context.Cause(ctx)
		case <-time.After(100 * time.Millisecond):
		}
	}
	return release, func() error {
		_, e := q.RenewAssetBackupPin(ctx, db.RenewAssetBackupPinParams{ID: id, LeaseUntil: timestamp(time.Now().Add(pinTTL))})
		return e
	}, nil
}
func timestamp(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
func copyDigest(dst io.Writer, src io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), src)
	return hex.EncodeToString(h.Sum(nil)), n, err
}
func digestFile(root *os.Root, name string) (string, int64, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	return copyDigest(io.Discard, f)
}
func validDigest(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
func validEntry(e Entry) bool {
	id, err := uuid.Parse(e.ID)
	return err == nil && e.ID == id.String() && fs.ValidPath(e.Key) && e.Key != "." && len(e.Key) <= 1024 && !strings.ContainsAny(e.Key, "\\:\x00\r\n") && e.Size >= 0 && e.Size <= assetstore.MaxPartSize*assetstore.MaxParts && validDigest(e.SHA256)
}
func openBackup(directory string) (*os.Root, error) {
	info, err := os.Lstat(directory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&0077 != 0 {
		return nil, ErrInvalid
	}
	return os.OpenRoot(directory)
}
func readSummary(root *os.Root) (Summary, error) {
	var s Summary
	f, err := root.Open("complete.json")
	if err != nil {
		return s, ErrInvalid
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil || len(raw) > 8192 || json.Unmarshal(raw, &s) != nil || s.Version != 1 || !validDigest(s.StoreID) || !validDigest(s.DatabaseSHA256) || !validDigest(s.ManifestSHA256) || s.Objects < 0 || s.Bytes < 0 {
		return s, ErrInvalid
	}
	return s, nil
}
func walk(root *os.Root, summary Summary, visit func(Entry) error) error {
	f, err := root.Open("manifest.jsonl")
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 16384)
	var header Header
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &header) != nil || header.Version != summary.Version || header.StoreID != summary.StoreID {
		return ErrInvalid
	}
	var count, total int64
	previous := ""
	for scanner.Scan() {
		var entry Entry
		if json.Unmarshal(scanner.Bytes(), &entry) != nil || !validEntry(entry) || entry.ID <= previous {
			return ErrInvalid
		}
		if err = visit(entry); err != nil {
			return err
		}
		previous = entry.ID
		count++
		total += entry.Size
		if count > summary.Objects || total > summary.Bytes {
			return ErrInvalid
		}
	}
	if err = scanner.Err(); err != nil {
		return err
	}
	if count != summary.Objects || total != summary.Bytes {
		return ErrInvalid
	}
	return nil
}

// Verify checks the completion marker, dump, manifest and every object. This
// establishes integrity, not provenance of an untrusted backup supplied by a third party.
func Verify(ctx context.Context, directory string) (Summary, error) {
	root, err := openBackup(directory)
	if err != nil {
		return Summary{}, err
	}
	defer root.Close()
	summary, err := readSummary(root)
	if err != nil {
		return summary, err
	}
	database, _, err := digestFile(root, "database.dump")
	if err != nil || database != summary.DatabaseSHA256 {
		return summary, ErrInvalid
	}
	manifest, _, err := digestFile(root, "manifest.jsonl")
	if err != nil || manifest != summary.ManifestSHA256 {
		return summary, ErrInvalid
	}
	err = walk(root, summary, func(entry Entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		hash, n, err := digestFile(root, "objects/"+entry.ID)
		if err != nil {
			return err
		}
		if hash != entry.SHA256 || n != entry.Size {
			return assetstore.ErrIntegrity
		}
		return nil
	})
	return summary, err
}

// RestoreObjects restores to the SAME configured storage identity as the dump.
// Moving to another bucket/root needs a separate metadata migration; silently
// rewriting receipt identities would leave restored upload/cleanup state unsafe.
func RestoreObjects(ctx context.Context, store *assetstore.Store, directory string) (Summary, error) {
	summary, err := Verify(ctx, directory)
	if err != nil {
		return summary, err
	}
	if store == nil || store.ID() != summary.StoreID {
		return summary, fmt.Errorf("restore storage identity differs from the database snapshot: %w", ErrInvalid)
	}
	root, err := openBackup(directory)
	if err != nil {
		return summary, err
	}
	defer root.Close()
	err = walk(root, summary, func(entry Entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		existing, e := store.Open(ctx, entry.Key, nil)
		if e == nil {
			digest, n, readErr := copyDigest(io.Discard, io.LimitReader(existing, entry.Size+1))
			existing.Close()
			if readErr != nil {
				return readErr
			}
			if n != entry.Size || digest != entry.SHA256 {
				return assetstore.ErrIntegrity
			}
			return nil
		}
		if !errors.Is(e, assetstore.ErrNotFound) {
			return e
		}
		file, e := root.Open("objects/" + entry.ID)
		if e != nil {
			return e
		}
		defer file.Close()
		upload, e := store.ResumeOrStart(ctx, entry.Key)
		if e != nil {
			return e
		}
		size := int64(8 << 20)
		if entry.Size > size*assetstore.MaxParts {
			size = assetstore.MaxPartSize
		}
		count := max(int64(1), (entry.Size+size-1)/size)
		if count > assetstore.MaxParts {
			return ErrInvalid
		}
		var parts []assetstore.Part
		for number := int64(1); number <= count; number++ {
			length := min(size, entry.Size-(number-1)*size)
			digest, _, e := copyDigest(io.Discard, io.NewSectionReader(file, (number-1)*size, length))
			if e != nil {
				return e
			}
			part, e := store.PutPart(ctx, upload, int32(number), assetstore.ObjectSpec{Size: length, SHA256: digest}, io.NewSectionReader(file, (number-1)*size, length))
			if e != nil {
				return e
			}
			parts = append(parts, part)
		}
		if _, e = store.Seal(ctx, upload, parts, assetstore.ObjectSpec{Size: entry.Size, SHA256: entry.SHA256}); e != nil {
			return e
		}
		return store.AbortStaging(ctx, entry.Key)
	})
	return summary, err
}

func syncPath(root *os.Root, name string) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
