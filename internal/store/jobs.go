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

type ClaimedJob struct {
	Job
	UserID   string
	Payload  json.RawMessage
	Attempts int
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

func (s *Store) FinishJob(id string, attempt int, status string, result any, errText string) (bool, error) {
	now := unix(s.now())
	var raw any
	if result != nil {
		b, err := json.Marshal(result)
		if err != nil {
			return false, err
		}
		raw = string(b)
	}
	res, err := s.db.Exec(`UPDATE jobs SET status=?,result=?,last_error=?,updated_at=?,finished_at=?,locked_until=NULL
		WHERE id=? AND status='running' AND attempts=?`,
		status, raw, nullIfEmpty(errText), now, now, id, attempt)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ClaimNextJob atomically leases one due job. Expired running jobs are retried
// too, so a process crash cannot leave durable work stuck forever.
func (s *Store) ClaimNextJob(lease time.Duration) (ClaimedJob, bool, error) {
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return ClaimedJob{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	var id string
	err = tx.QueryRow(`SELECT id FROM jobs
		WHERE (status='queued' AND run_at<=?) OR (status='running' AND locked_until IS NOT NULL AND locked_until<=?)
		ORDER BY created_at LIMIT 1`, now, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ClaimedJob{}, false, nil
	}
	if err != nil {
		return ClaimedJob{}, false, err
	}
	res, err := tx.Exec(`UPDATE jobs SET status='running',attempts=attempts+1,locked_until=?,updated_at=?,
		last_error=CASE WHEN status='running' THEN 'previous worker lease expired' ELSE last_error END
		WHERE id=? AND ((status='queued' AND run_at<=?) OR (status='running' AND locked_until<=?))`,
		now+int64(lease/time.Second), now, id, now, now)
	if err != nil {
		return ClaimedJob{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return ClaimedJob{}, false, err
	}
	var j ClaimedJob
	var created, updated int64
	var payload string
	err = tx.QueryRow(`SELECT id,user_id,kind,payload,status,attempts,created_at,updated_at FROM jobs WHERE id=?`, id).
		Scan(&j.ID, &j.UserID, &j.Kind, &payload, &j.Status, &j.Attempts, &created, &updated)
	if err != nil {
		return ClaimedJob{}, false, err
	}
	j.Payload = json.RawMessage(payload)
	j.CreatedAt, j.UpdatedAt = fromUnix(created), fromUnix(updated)
	if err := tx.Commit(); err != nil {
		return ClaimedJob{}, false, err
	}
	return j, true, nil
}

// TouchJobLease extends a running job's lease.
func (s *Store) TouchJobLease(id string, attempt int, lease time.Duration) (bool, error) {
	now := unix(s.now())
	res, err := s.db.Exec(`UPDATE jobs SET locked_until=?,updated_at=? WHERE id=? AND status='running' AND attempts=?`,
		now+int64(lease/time.Second), now, id, attempt)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RetryJob requeues a failed attempt unless all attempts were consumed.
func (s *Store) RetryJob(id string, attempt int, errText string, delay time.Duration) (bool, error) {
	now := unix(s.now())
	var status string
	err := s.db.QueryRow(`UPDATE jobs SET status=CASE WHEN attempts>=max_attempts THEN 'dead' ELSE 'queued' END,
		run_at=?,locked_until=NULL,last_error=?,updated_at=?,
		finished_at=CASE WHEN attempts>=max_attempts THEN ? ELSE NULL END WHERE id=? AND status='running' AND attempts=?
		RETURNING status`,
		now+int64(delay/time.Second), nullIfEmpty(errText), now, now, id, attempt).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return status == "queued", nil
}

// RequeueRunningJobs releases leases left by workers during graceful
// shutdown. This database supports a single writer/instance; expired leases
// are the multi-process recovery mechanism.
func (s *Store) RequeueRunningJobs() error {
	_, err := s.db.Exec(`UPDATE jobs SET status='queued',locked_until=NULL,updated_at=? WHERE status='running'`, unix(s.now()))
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
