package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

type IdempotencyRecord struct {
	Code        int
	Body        []byte
	RequestHash string
}

var ErrIdempotencyConflict = errors.New("idempotency key reused with a different request")

// WithIdempotency atomically claims key, executes work and stores its response
// in the same transaction. Concurrent callers wait for the first writer and
// then replay the completed response. If work fails, the whole transaction and
// its claim are rolled back.
func (s *Store) WithIdempotency(userID, key, requestHash string, work func(tx *sql.Tx) (code int, body []byte, err error)) (IdempotencyRecord, bool, error) {
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return IdempotencyRecord{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM idempotency_keys WHERE user_id=? AND key=? AND expires_at<=?`, userID, key, now); err != nil {
		return IdempotencyRecord{}, false, err
	}
	res, err := tx.Exec(`INSERT INTO idempotency_keys(user_id,key,request_hash,response_code,response_body,created_at,expires_at)
		VALUES(?,?,?,0,'',?,?) ON CONFLICT(user_id,key) DO NOTHING`,
		userID, key, requestHash, now, now+86400)
	if err != nil {
		return IdempotencyRecord{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return IdempotencyRecord{}, false, err
	}
	if n == 0 {
		var rec IdempotencyRecord
		var body string
		err := tx.QueryRow(`SELECT request_hash,response_code,response_body FROM idempotency_keys WHERE user_id=? AND key=?`, userID, key).
			Scan(&rec.RequestHash, &rec.Code, &body)
		if err != nil {
			return IdempotencyRecord{}, false, err
		}
		if rec.RequestHash != requestHash {
			return IdempotencyRecord{}, false, ErrIdempotencyConflict
		}
		if rec.Code == 0 {
			return IdempotencyRecord{}, false, errors.New("idempotency request is still pending")
		}
		rec.Body = []byte(body)
		_ = tx.Commit()
		return rec, true, nil
	}
	code, body, err := work(tx)
	if err != nil {
		return IdempotencyRecord{}, false, err
	}
	if code == 0 {
		code = 200
	}
	if _, err := tx.Exec(`UPDATE idempotency_keys SET response_code=?,response_body=? WHERE user_id=? AND key=?`,
		code, string(body), userID, key); err != nil {
		return IdempotencyRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return IdempotencyRecord{}, false, err
	}
	return IdempotencyRecord{Code: code, Body: body, RequestHash: requestHash}, false, nil
}

func (s *Store) IdempotencyGet(userID, key string) (IdempotencyRecord, bool, error) {
	var rec IdempotencyRecord
	var body string
	err := s.db.QueryRow(`SELECT response_code,response_body,request_hash FROM idempotency_keys
		WHERE user_id=? AND key=? AND expires_at>?`, userID, key, unix(s.now())).
		Scan(&rec.Code, &body, &rec.RequestHash)
	if errors.Is(err, sql.ErrNoRows) {
		return IdempotencyRecord{}, false, nil
	}
	if err != nil {
		return IdempotencyRecord{}, false, err
	}
	rec.Body = []byte(body)
	return rec, true, nil
}

func (s *Store) IdempotencyPut(userID, key, requestHash string, code int, body []byte) error {
	now := s.now()
	_, err := s.db.Exec(`INSERT INTO idempotency_keys(user_id,key,request_hash,response_code,response_body,created_at,expires_at)
		VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(user_id,key) DO NOTHING`,
		userID, key, requestHash, code, string(body), unix(now), unix(now.Add(24*time.Hour)))
	return err
}

type Job struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
	FinishedAt *time.Time      `json:"finished_at"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      string          `json:"error,omitempty"`
}

func (s *Store) CreateJob(userID, kind string, payload any) (Job, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Job{}, err
	}
	defer func() { _ = tx.Rollback() }()
	j, err := s.CreateJobTx(tx, userID, kind, payload)
	if err != nil {
		return Job{}, err
	}
	if err := tx.Commit(); err != nil {
		return Job{}, err
	}
	return j, nil
}

func (s *Store) CreateJobTx(tx *sql.Tx, userID, kind string, payload any) (Job, error) {
	raw := []byte("{}")
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return Job{}, err
		}
		raw = b
	}
	now := unix(s.now())
	j := Job{ID: uuid.Must(uuid.NewV7()).String(), Kind: kind, Status: "queued", CreatedAt: fromUnix(now), UpdatedAt: fromUnix(now)}
	_, err := tx.Exec(`INSERT INTO jobs(id,user_id,kind,payload,status,run_at,created_at,updated_at) VALUES(?,?,?,?,'queued',?,?,?)`,
		j.ID, userID, j.Kind, string(raw), now, now, now)
	return j, err
}

func (s *Store) FinishJob(id, status string, result any, errText string) error {
	now := unix(s.now())
	var raw any
	if result != nil {
		b, err := json.Marshal(result)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	_, err := s.db.Exec(`UPDATE jobs SET status=?,result=?,last_error=?,updated_at=?,finished_at=? WHERE id=?`,
		status, raw, nullIfEmpty(errText), now, now, id)
	return err
}

func (s *Store) GetJob(userID, id string) (Job, error) {
	var j Job
	var created, updated int64
	var finished sql.NullInt64
	var result, errText sql.NullString
	err := s.db.QueryRow(`SELECT id,kind,status,created_at,updated_at,finished_at,result,COALESCE(last_error,'')
		FROM jobs WHERE id=? AND user_id=?`, id, userID).
		Scan(&j.ID, &j.Kind, &j.Status, &created, &updated, &finished, &result, &errText)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	j.CreatedAt, j.UpdatedAt = fromUnix(created), fromUnix(updated)
	if finished.Valid {
		v := fromUnix(finished.Int64)
		j.FinishedAt = &v
	}
	if result.Valid {
		j.Result = json.RawMessage(result.String)
	}
	j.Error = errText.String
	return j, nil
}
