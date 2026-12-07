package bridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"time"
)

const offlineSchema = `CREATE TABLE IF NOT EXISTS offline_receipts(
    sequence INTEGER PRIMARY KEY AUTOINCREMENT, ref BLOB NOT NULL UNIQUE,
    digest BLOB NOT NULL, expires INTEGER NOT NULL, confirmed INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS offline_expiry ON offline_receipts(expires);`

var ErrSequenceConflict = errors.New("offline sequence already used for different content")
var errUnconfirmed = errors.New("offline delivery could not be confirmed")

// SendOnce reserves an OIM sequence on disk before crossing the transport
// boundary. A crash, timeout or duplicate while that send is in flight cannot
// repeat the send. If acceptance was ambiguous, report failure rather than ACK.
// Only the opaque sequence, content digest, expiration and outcome are stored.
func (h *Hub) SendOnce(ctx context.Context, id, text string, ref [32]byte, expires time.Time) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM offline_receipts WHERE expires<=?`, time.Now().Unix()); err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(text))
	res, err := tx.ExecContext(ctx, `INSERT INTO offline_receipts(ref,digest,expires) VALUES(?,?,?) ON CONFLICT(ref) DO NOTHING`, ref[:], digest[:], expires.Unix())
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var prior []byte
		var confirmed bool
		if err := tx.QueryRowContext(ctx, `SELECT digest,confirmed FROM offline_receipts WHERE ref=?`, ref[:]).Scan(&prior, &confirmed); err != nil {
			return err
		}
		if !bytes.Equal(prior, digest[:]) {
			return ErrSequenceConflict
		}
		if !confirmed {
			return errUnconfirmed
		}
		return nil
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := h.Send(ctx, id, text); err != nil {
		return err
	}
	// The client may already have disconnected. Record the outcome anyway;
	// using the reservation's unique row ID avoids racing an account reset.
	_, err = h.db.Exec(`UPDATE offline_receipts SET confirmed=1 WHERE sequence=?`, seq)
	return err
}
