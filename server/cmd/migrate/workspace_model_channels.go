package main

import (
	"context"
	"crypto/sha256"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

// Seal uses a random nonce. SQL can group identical ciphertext and keyless
// endpoints, but independently sealed copies need the deployment key. Run
// before dropping legacy columns so an unavailable key leaves them intact.
func mergeModelChannels(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `LOCK TABLE workspace_model, workspace_model_channel IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT workspace_id::text, base_url, id::text, api_key_encrypted
            FROM workspace_model_channel WHERE (workspace_id, base_url) IN (
                SELECT workspace_id, base_url FROM workspace_model_channel WHERE length(api_key_encrypted)>0
                GROUP BY workspace_id, base_url HAVING count(*) > 1
            ) AND length(api_key_encrypted)>0 ORDER BY workspace_id, base_url, created_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		type merge struct{ workspace, from, to string }
		var merges []merge
		var box *secretbox.Box
		var prevWorkspace, prevURL string
		seen := make(map[[sha256.Size]byte]string)
		for rows.Next() {
			var ws, url, id string
			var encrypted []byte
			if err := rows.Scan(&ws, &url, &id, &encrypted); err != nil {
				return err
			}
			if box == nil {
				key, err := secretbox.LoadKey("MULTICA_VCS_SECRET_KEY")
				if err != nil {
					return err
				}
				box, err = secretbox.New(key)
				if err != nil {
					return err
				}
			}
			if ws != prevWorkspace || url != prevURL {
				clear(seen)
				prevWorkspace, prevURL = ws, url
			}
			plain, err := box.Open(encrypted)
			if err != nil {
				return errors.New("cannot read existing model keys; verify MULTICA_VCS_SECRET_KEY and retry migration")
			}
			digest := sha256.Sum256(plain)
			clear(plain)
			if first, ok := seen[digest]; ok {
				merges = append(merges, merge{ws, id, first})
			} else {
				seen[digest] = id
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, m := range merges {
			if _, err := tx.Exec(ctx, `UPDATE workspace_model SET channel_id=$3 WHERE workspace_id=$1 AND channel_id=$2`, m.workspace, m.from, m.to); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM workspace_model_channel WHERE workspace_id=$1 AND id=$2`, m.workspace, m.from); err != nil {
				return err
			}
		}
		return nil
	})
}
