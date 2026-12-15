package credential

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrProvisioningJournalUnavailable = errors.New("credential provisioning journal unavailable")
	ErrProvisioningJournalConflict = errors.New("credential provisioning journal record already exists")
)

type ProvisioningJournalPhase string

const (
	ProvisioningPhaseBeginIntent ProvisioningJournalPhase = "begin_intent"
	ProvisioningPhaseHostPending ProvisioningJournalPhase = "host_pending"
	ProvisioningPhasePayloadPersisted ProvisioningJournalPhase = "payload_persisted"
)

type ProvisioningJournalRecord struct {
	RequestID string
	CredentialRef string
	Phase ProvisioningJournalPhase
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ProvisioningJournal persists only a random request ID, Host-issued reference,
// and coarse lifecycle phase. It MUST NOT persist a provisioning handle, secret, DEK,
// KEK, wrapped DEK, or provider request body.
type ProvisioningJournal interface {
	RecordIntent(context.Context, string) error
	BindReference(context.Context, string, string) error
	CompleteRequest(context.Context, string) error
	RecordPending(context.Context, string) error
	MarkPayloadPersisted(context.Context, string) error
	Incomplete(context.Context) ([]ProvisioningJournalRecord, error)
	Complete(context.Context, string) error
}

type SQLiteProvisioningJournal struct { db *sql.DB }

func NewSQLiteProvisioningJournal(ctx context.Context, dsn string) (*SQLiteProvisioningJournal, error) {
	if ctx==nil{return nil,ErrProvisioningJournalUnavailable}
	if err:=ctx.Err();err!=nil{return nil,err}
	db,err:=sql.Open("sqlite",withCredentialBusyTimeout(dsn,5000))
	if err!=nil{return nil,fmt.Errorf("%w: open SQLite",ErrProvisioningJournalUnavailable)}
	j:=&SQLiteProvisioningJournal{db:db}
	fail:=func(err error)(*SQLiteProvisioningJournal,error){_ = db.Close();return nil,err}
	var tableCount int
	if err:=db.QueryRowContext(ctx,"SELECT count(*) FROM sqlite_master WHERE type='table' AND name='credential_provisioning_journal'").Scan(&tableCount);err!=nil{
		return fail(fmt.Errorf("%w: inspect journal schema",ErrProvisioningJournalUnavailable))
	}
	if tableCount==0 {
		if _,err:=db.ExecContext(ctx,`CREATE TABLE credential_provisioning_journal (
			request_id TEXT NOT NULL UNIQUE,
			credential_ref TEXT UNIQUE,
			phase TEXT NOT NULL CHECK(phase IN ('begin_intent','host_pending','payload_persisted')),
			created_at_unix_ms INTEGER NOT NULL,
			updated_at_unix_ms INTEGER NOT NULL
		)`);err!=nil{return fail(fmt.Errorf("%w: create journal schema",ErrProvisioningJournalUnavailable))}
		return j,nil
	}
	rows,err:=db.QueryContext(ctx,"PRAGMA table_info(credential_provisioning_journal)")
	if err!=nil{return fail(fmt.Errorf("%w: inspect journal columns",ErrProvisioningJournalUnavailable))}
	hasRequestID:=false
	for rows.Next(){var cid,notnull,pk int;var name,typ string;var def any
		if err:=rows.Scan(&cid,&name,&typ,&notnull,&def,&pk);err!=nil{_ = rows.Close();return fail(fmt.Errorf("%w: read journal columns",ErrProvisioningJournalUnavailable))}
		if name=="request_id"{hasRequestID=true}
	}
	if err:=rows.Err();err!=nil{_ = rows.Close();return fail(fmt.Errorf("%w: iterate journal columns",ErrProvisioningJournalUnavailable))}
	_ = rows.Close()
	if !hasRequestID {
		tx,err:=db.BeginTx(ctx,nil)
		if err!=nil{return fail(fmt.Errorf("%w: begin journal migration",ErrProvisioningJournalUnavailable))}
		_,err=tx.ExecContext(ctx,"ALTER TABLE credential_provisioning_journal RENAME TO credential_provisioning_journal_legacy")
		if err==nil {
			_,err=tx.ExecContext(ctx,`CREATE TABLE credential_provisioning_journal (
				request_id TEXT NOT NULL UNIQUE,
				credential_ref TEXT UNIQUE,
				phase TEXT NOT NULL CHECK(phase IN ('begin_intent','host_pending','payload_persisted')),
				created_at_unix_ms INTEGER NOT NULL,
				updated_at_unix_ms INTEGER NOT NULL
			)`)
		}
		if err==nil {
			_,err=tx.ExecContext(ctx,`INSERT INTO credential_provisioning_journal(request_id,credential_ref,phase,created_at_unix_ms,updated_at_unix_ms)
				SELECT 'legacy:'||credential_ref,credential_ref,phase,created_at_unix_ms,updated_at_unix_ms FROM credential_provisioning_journal_legacy`)
		}
		if err==nil{_,err=tx.ExecContext(ctx,"DROP TABLE credential_provisioning_journal_legacy")}
		if err!=nil{_ = tx.Rollback();return fail(fmt.Errorf("%w: migrate journal schema",ErrProvisioningJournalUnavailable))}
		if err:=tx.Commit();err!=nil{return fail(fmt.Errorf("%w: commit journal migration",ErrProvisioningJournalUnavailable))}
	}
	return j,nil
}

func (j *SQLiteProvisioningJournal) RecordIntent(ctx context.Context,requestID string)error{
	if err:=validateJournalContext(j,ctx);err!=nil{return err}
	if requestID=="" || len(requestID)>128 || stringsTrimSpace(requestID)!=requestID{return ErrProvisioningJournalConflict}
	now:=time.Now().UTC().UnixMilli()
	_,err:=j.db.ExecContext(ctx,`INSERT INTO credential_provisioning_journal(request_id,credential_ref,phase,created_at_unix_ms,updated_at_unix_ms) VALUES(?,NULL,?,?,?)`,
		requestID,string(ProvisioningPhaseBeginIntent),now,now)
	if err!=nil{if isSQLiteConstraint(err){return ErrProvisioningJournalConflict};return fmt.Errorf("%w: record begin intent",ErrProvisioningJournalUnavailable)}
	return nil
}

func (j *SQLiteProvisioningJournal) BindReference(ctx context.Context,requestID,ref string)error{
	if err:=validateJournalContext(j,ctx);err!=nil{return err}
	if requestID=="" || validateCredentialRef(ref)!=nil{return ErrProvisioningJournalConflict}
	res,err:=j.db.ExecContext(ctx,`UPDATE credential_provisioning_journal SET credential_ref=?,phase=?,updated_at_unix_ms=? WHERE request_id=? AND phase=? AND credential_ref IS NULL`,
		ref,string(ProvisioningPhaseHostPending),time.Now().UTC().UnixMilli(),requestID,string(ProvisioningPhaseBeginIntent))
	if err!=nil{return fmt.Errorf("%w: bind Host credential reference",ErrProvisioningJournalUnavailable)}
	n,_:=res.RowsAffected();if n!=1{return ErrProvisioningJournalConflict};return nil
}

func (j *SQLiteProvisioningJournal) CompleteRequest(ctx context.Context,requestID string)error{
	if err:=validateJournalContext(j,ctx);err!=nil{return err}
	_,err:=j.db.ExecContext(ctx,"DELETE FROM credential_provisioning_journal WHERE request_id=?",requestID)
	if err!=nil{return fmt.Errorf("%w: complete begin intent",ErrProvisioningJournalUnavailable)}
	return nil
}

func (j *SQLiteProvisioningJournal) RecordPending(ctx context.Context, ref string) error {
	if err:=validateJournalContext(j,ctx); err!=nil{return err}
	if err:=validateCredentialRef(ref); err!=nil{return err}
	now:=time.Now().UTC().UnixMilli()
	res,err:=j.db.ExecContext(ctx,`INSERT INTO credential_provisioning_journal
		(request_id,credential_ref,phase,created_at_unix_ms,updated_at_unix_ms) VALUES(?,?,?,?,?)`,
		"legacy:"+ref,ref,string(ProvisioningPhaseHostPending),now,now)
	if err!=nil {
		if isSQLiteConstraint(err) { return ErrProvisioningJournalConflict }
		return fmt.Errorf("%w: record pending attempt",ErrProvisioningJournalUnavailable)
	}
	rows,_:=res.RowsAffected()
	if rows!=1{return ErrProvisioningJournalConflict}
	return nil
}

func (j *SQLiteProvisioningJournal) MarkPayloadPersisted(ctx context.Context,ref string) error {
	if err:=validateJournalContext(j,ctx);err!=nil{return err}
	res,err:=j.db.ExecContext(ctx,`UPDATE credential_provisioning_journal
		SET phase=?,updated_at_unix_ms=? WHERE credential_ref=? AND phase=?`,
		string(ProvisioningPhasePayloadPersisted),time.Now().UTC().UnixMilli(),ref,string(ProvisioningPhaseHostPending))
	if err!=nil{return fmt.Errorf("%w: update payload phase",ErrProvisioningJournalUnavailable)}
	rows,_:=res.RowsAffected()
	if rows!=1{return ErrProvisioningJournalConflict}
	return nil
}

func (j *SQLiteProvisioningJournal) Incomplete(ctx context.Context) ([]ProvisioningJournalRecord,error) {
	if err:=validateJournalContext(j,ctx);err!=nil{return nil,err}
	rows,err:=j.db.QueryContext(ctx,`SELECT request_id,COALESCE(credential_ref,''),phase,created_at_unix_ms,updated_at_unix_ms
		FROM credential_provisioning_journal ORDER BY created_at_unix_ms,credential_ref`)
	if err!=nil{return nil,fmt.Errorf("%w: list incomplete attempts",ErrProvisioningJournalUnavailable)}
	defer rows.Close()
	var records []ProvisioningJournalRecord
	for rows.Next(){
		var r ProvisioningJournalRecord
		var phase string
		var created,updated int64
		if err:=rows.Scan(&r.RequestID,&r.CredentialRef,&phase,&created,&updated);err!=nil{return nil,fmt.Errorf("%w: decode journal record",ErrProvisioningJournalUnavailable)}
		r.Phase=ProvisioningJournalPhase(phase)
		r.CreatedAt=time.UnixMilli(created).UTC()
		r.UpdatedAt=time.UnixMilli(updated).UTC()
		if r.Phase!=ProvisioningPhaseBeginIntent && r.Phase!=ProvisioningPhaseHostPending && r.Phase!=ProvisioningPhasePayloadPersisted{return nil,ErrProvisioningJournalUnavailable}
		if r.Phase==ProvisioningPhaseBeginIntent && r.CredentialRef!="" {return nil,ErrProvisioningJournalUnavailable}
		if r.Phase!=ProvisioningPhaseBeginIntent && r.CredentialRef=="" {return nil,ErrProvisioningJournalUnavailable}
		records=append(records,r)
	}
	if err:=rows.Err();err!=nil{return nil,fmt.Errorf("%w: iterate journal records",ErrProvisioningJournalUnavailable)}
	return records,nil
}

func (j *SQLiteProvisioningJournal) Complete(ctx context.Context,ref string) error {
	if err:=validateJournalContext(j,ctx);err!=nil{return err}
	if _,err:=j.db.ExecContext(ctx,`DELETE FROM credential_provisioning_journal WHERE credential_ref=?`,ref);err!=nil{
		return fmt.Errorf("%w: complete journal record",ErrProvisioningJournalUnavailable)
	}
	return nil
}

func (j *SQLiteProvisioningJournal) Close() error {
	if j==nil || j.db==nil{return nil}
	return j.db.Close()
}

func validateJournalContext(j *SQLiteProvisioningJournal,ctx context.Context) error {
	if j==nil || j.db==nil || ctx==nil{return ErrProvisioningJournalUnavailable}
	return ctx.Err()
}

func stringsTrimSpace(s string)string{return strings.TrimSpace(s)}

func isSQLiteConstraint(err error) bool {
	return err!=nil && (stringsContains(err.Error(),"constraint") || stringsContains(err.Error(),"UNIQUE"))
}
func stringsContains(s,sub string) bool {
	for i:=0;i+len(sub)<=len(s);i++ { if s[i:i+len(sub)]==sub{return true} }
	return false
}
