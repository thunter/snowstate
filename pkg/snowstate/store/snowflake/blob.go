package snowflake

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"time"

	sf "github.com/snowflakedb/gosnowflake/v2"

	"github.com/thunter/snowstate/pkg/snowstate/store"
)

// blobPathRE guards the paths spliced into PUT, GET and REMOVE. Keys and
// version IDs already fit it; this keeps a corrupt row from reaching SQL.
var blobPathRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

func checkBlobPath(p string) error {
	if !blobPathRE.MatchString(p) {
		return fmt.Errorf("snowflake: bad blob path %q", p)
	}
	return nil
}

func (s *Store) stage(key string) string { return "@" + s.dataTable(key, "STATE_BLOBS") }

// PutBlob implements store.Store. The body is already gzipped, so the driver
// stores it as given rather than compressing it again.
func (s *Store) PutBlob(ctx context.Context, key, versionID string, gz []byte) (string, error) {
	p := key + "/" + versionID + ".json.gz"
	if err := checkBlobPath(p); err != nil {
		return "", err
	}
	cfg := sf.UploadStreamConfig{
		DestPrefix:  path.Dir(p),
		Compression: sf.CompressionNone,
		Overwrite:   sf.ConfigBoolTrue,
	}
	err := retry(ctx, func() error {
		c, collect := s.tagged(ctx, "blob_put")
		defer collect()
		conn, err := s.db.Conn(c)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close() }()
		start := time.Now()
		err = conn.Raw(func(raw any) error {
			sc, ok := raw.(sf.SnowflakeConnection)
			if !ok {
				return errors.New("snowflake: driver connection has no UploadStream")
			}
			return sc.UploadStreamWithConfig(c, s.stage(key), path.Base(p), bytes.NewReader(gz), cfg)
		})
		s.observe("blob_put", start, err)
		return err
	})
	if err != nil {
		return "", err
	}
	return p, nil
}

// GetBlob implements store.Store.
func (s *Store) GetBlob(ctx context.Context, key, p string) ([]byte, error) {
	if err := checkBlobPath(p); err != nil {
		return nil, err
	}
	var out []byte
	err := retry(ctx, func() error {
		c, collect := s.tagged(ctx, "blob_get")
		defer collect()
		conn, err := s.db.Conn(c)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close() }()
		start := time.Now()
		err = conn.Raw(func(raw any) error {
			sc, ok := raw.(sf.SnowflakeConnection)
			if !ok {
				return errors.New("snowflake: driver connection has no DownloadStream")
			}
			r, err := sc.DownloadStream(c, s.stage(key), p)
			if err != nil {
				return err
			}
			defer func() { _ = r.Close() }()
			out, err = io.ReadAll(r)
			return err
		})
		s.observe("blob_get", start, err)
		if errorNumber(err) == codeFileNotFound {
			return store.ErrNotFound
		}
		return err
	})
	return out, err
}

// RemoveBlob implements store.Store.
func (s *Store) RemoveBlob(ctx context.Context, key, p string) error {
	if err := checkBlobPath(p); err != nil {
		return err
	}
	_, err := s.exec(ctx, s.db, "blob_remove", fmt.Sprintf("REMOVE '%s/%s'", s.stage(key), p))
	return classify(err)
}

// ListBlobs implements store.Store.
func (s *Store) ListBlobs(ctx context.Context) ([]store.Blob, error) {
	schemas, err := s.dataSchemas(ctx)
	if err != nil {
		return nil, err
	}
	var out []store.Blob
	for _, schema := range schemas {
		rows, err := s.query(ctx, s.db, "blob_list", "LIST '@"+s.table(schema, "STATE_BLOBS")+"'")
		if err != nil {
			return nil, classify(err)
		}
		err = func() error {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var name, md5, modified string
				var size sql.NullInt64
				if err := rows.Scan(&name, &size, &md5, &modified); err != nil {
					return err
				}
				// LIST returns state_blobs/<key>/<version>.json.gz.
				_, rel, ok := strings.Cut(name, "/")
				if !ok {
					continue
				}
				out = append(out, store.Blob{Path: rel, Key: path.Dir(rel), LastModified: listTime(modified)})
			}
			return rows.Err()
		}()
		if err != nil {
			return nil, classify(err)
		}
	}
	return out, nil
}

// listTime parses a stage LIST last_modified value. Snowflake writes the day
// without a leading zero ("Sat, 5 Dec 2026 ..."), which time.RFC1123 rejects.
// A value that doesn't parse gives the zero time, meaning "unknown age".
func listTime(s string) time.Time {
	t, _ := time.Parse("Mon, 2 Jan 2006 15:04:05 MST", s)
	return t
}
