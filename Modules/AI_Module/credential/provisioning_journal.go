package credential

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrProvisioningJournalUnavailable = errors.New("credential provisioning journal unavailable")
	ErrProvisioningJournalConflict = errors.New("credential provisioning journal record already exists")
)

type ProvisioningJournalPhase string

const (
	ProvisioningPhaseHostPending ProvisioningJournalPhase = "host_pending"
	ProvisioningPhasePayloadPersisted ProvisioningJournalPhase = "payload_persisted"
)

type ProvisioningJournalRecord struct {
	CredentialRef string
	Phase ProvisioningJournalPhase
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ProvisioningJournal persists only the Host-issued reference and coarse
// lifecycle phase. It MUST NOT persist a provisioning handle, secret, DEK,
// KEK, wrapped DEK, or provider request body.
type ProvisioningJournal interface {
	RecordPending(context.Context, string) error
	MarkPayloadPersisted(context.Context, string) error
	Incomplete(context.Context) ([]ProvisioningJournalRecord, error)
	Complete(context.Context, string) error
}

type SQLiteProvisioningJournal struct { db *sql.DB }

func NewSQLiteProvisioningJournal(ctx context.Context, dsn string) (*SQLiteProvisioningJournal, error) {
	if ctx == nil { return nil, ErrProvisioningJournalUnavailable }
	if err := ctx.Err(); err != nil { return nil, err }
	db, err := sql.Open("sqlite", withCredentialBusyTimeout(dsn, 5000))
	if err != nil { return nil, fmt.Errorf("%w: open SQLite", ErrProvisioningJournalUnavailable) }
	j := &SQLiteProvisioningJournal{db:db}
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS credential_provisioning_journal (
			credential_ref TEXT PRIMARY KEY,
			phase TEXT NOT NULL CHECK (phase IN ('host_pending','payload_persisted')),
			created_at_unix_ms INTEGER NOT NULL,
			updated_at_unix_ms INTEGER NOT NULL
		)
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%w: initialize SQLite journal", ErrProvisioningJournalUnavailable)
	}
	return j,nil
}

func (j *SQLiteProvisioningJournal) RecordPending(ctx context.Context, ref string) error {
	if err:=validateJournalContext(j,ctx); err!=nil{return err}
	if err:=validateCredentialRef(ref); err!=nil{return err}
	now:=time.Now().UTC().UnixMilli()
	res,err:=j.db.ExecContext(ctx,`INSERT INTO credential_provisioning_journal
		(credential_ref,phase,created_at_unix_ms,updated_at_unix_ms) VALUES(?,?,?,?)`,
		ref,string(ProvisioningPhaseHostPending),now,now)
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
	rows,err:=j.db.QueryContext(ctx,`SELECT credential_ref,phase,created_at_unix_ms,updated_at_unix_ms
		FROM credential_provisioning_journal ORDER BY created_at_unix_ms,credential_ref`)
	if err!=nil{return nil,fmt.Errorf("%w: list incomplete attempts",ErrProvisioningJournalUnavailable)}
	defer rows.Close()
	var records []ProvisioningJournalRecord
	for rows.Next(){
		var r ProvisioningJournalRecord
		var phase string
		var created,updated int64
		if err:=rows.Scan(&r.CredentialRef,&phase,&created,&updated);err!=nil{return nil,fmt.Errorf("%w: decode journal record",ErrProvisioningJournalUnavailable)}
		r.Phase=ProvisioningJournalPhase(phase)
		r.CreatedAt=time.UnixMilli(created).UTC()
		r.UpdatedAt=time.UnixMilli(updated).UTC()
		if r.Phase!=ProvisioningPhaseHostPending && r.Phase!=ProvisioningPhasePayloadPersisted{return nil,ErrProvisioningJournalUnavailable}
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

func isSQLiteConstraint(err error) bool {
	return err!=nil && (stringsContains(err.Error(),"constraint") || stringsContains(err.Error(),"UNIQUE"))
}
func stringsContains(s,sub string) bool {
	for i:=0;i+len(sub)<=len(s);i++ { if s[i:i+len(sub)]==sub{return true} }
	return false
}
