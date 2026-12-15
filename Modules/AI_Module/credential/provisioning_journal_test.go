package credential

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestSQLiteProvisioningJournalPersistsOnlyLifecycleMetadata(t *testing.T) {
	ctx:=context.Background()
	dsn:="file:"+filepath.ToSlash(filepath.Join(t.TempDir(),"journal.db"))
	journal,err:=NewSQLiteProvisioningJournal(ctx,dsn)
	if err!=nil{t.Fatal(err)}
	if err:=journal.RecordPending(ctx,"cred_journal_test");err!=nil{t.Fatal(err)}
	if err:=journal.MarkPayloadPersisted(ctx,"cred_journal_test");err!=nil{t.Fatal(err)}
	if err:=journal.Close();err!=nil{t.Fatal(err)}

	reopened,err:=NewSQLiteProvisioningJournal(ctx,dsn)
	if err!=nil{t.Fatal(err)}
	defer reopened.Close()
	records,err:=reopened.Incomplete(ctx)
	if err!=nil{t.Fatal(err)}
	if len(records)!=1 || records[0].CredentialRef!="cred_journal_test" || records[0].Phase!=ProvisioningPhasePayloadPersisted{
		t.Fatalf("reopened journal records = %#v",records)
	}
	// The schema intentionally contains only the credential reference, phase,
	// and timestamps. No handle, secret, DEK, KEK, or wrapped key is journaled.
	rows,err:=reopened.db.QueryContext(ctx,"PRAGMA table_info(credential_provisioning_journal)")
	if err!=nil{t.Fatal(err)}
	defer rows.Close()
	var columns []string
	for rows.Next(){var cid,notnull,pk int;var name,typ string;var defaultValue any
		if err:=rows.Scan(&cid,&name,&typ,&notnull,&defaultValue,&pk);err!=nil{t.Fatal(err)}
		columns=append(columns,name)
	}
	if len(columns)!=5 || columns[0]!="request_id" || columns[1]!="credential_ref" || columns[2]!="phase"{
		t.Fatalf("unexpected journal columns: %v",columns)
	}
}

func TestSQLiteProvisioningJournalRejectsDuplicateAndCompletesIdempotently(t *testing.T){
	ctx:=context.Background()
	journal,err:=NewSQLiteProvisioningJournal(ctx,"file:"+filepath.ToSlash(filepath.Join(t.TempDir(),"journal.db")))
	if err!=nil{t.Fatal(err)}
	defer journal.Close()
	if err:=journal.RecordPending(ctx,"cred_duplicate");err!=nil{t.Fatal(err)}
	if err:=journal.RecordPending(ctx,"cred_duplicate");!errors.Is(err,ErrProvisioningJournalConflict){t.Fatalf("duplicate error=%v",err)}
	if err:=journal.Complete(ctx,"cred_duplicate");err!=nil{t.Fatal(err)}
	if err:=journal.Complete(ctx,"cred_duplicate");err!=nil{t.Fatalf("idempotent completion: %v",err)}
	records,err:=journal.Incomplete(ctx)
	if err!=nil{t.Fatal(err)}
	if len(records)!=0{t.Fatalf("records after completion=%v",records)}
}

func TestSQLiteProvisioningJournalRejectsCanceledContext(t *testing.T){
	ctx:=context.Background()
	journal,err:=NewSQLiteProvisioningJournal(ctx,"file:"+filepath.ToSlash(filepath.Join(t.TempDir(),"journal.db")))
	if err!=nil{t.Fatal(err)}
	defer journal.Close()
	canceled,cancel:=context.WithCancel(ctx);cancel()
	if err:=journal.RecordPending(canceled,"cred_cancelled");!errors.Is(err,context.Canceled){t.Fatalf("error=%v, want context canceled",err)}
}

func TestSQLiteProvisioningJournalPersistsUnresolvedBeginIntent(t *testing.T){
	ctx:=context.Background()
	dsn:="file:"+filepath.ToSlash(filepath.Join(t.TempDir(),"intent.db"))
	journal,err:=NewSQLiteProvisioningJournal(ctx,dsn);if err!=nil{t.Fatal(err)}
	if err:=journal.RecordIntent(ctx,"stable-request-id");err!=nil{t.Fatal(err)}
	if err:=journal.Close();err!=nil{t.Fatal(err)}
	reopened,err:=NewSQLiteProvisioningJournal(ctx,dsn);if err!=nil{t.Fatal(err)}
	defer reopened.Close()
	records,err:=reopened.Incomplete(ctx);if err!=nil{t.Fatal(err)}
	if len(records)!=1 || records[0].RequestID!="stable-request-id" || records[0].CredentialRef!="" || records[0].Phase!=ProvisioningPhaseBeginIntent{
		t.Fatalf("unresolved intent after restart = %#v",records)
	}
	if err:=reopened.BindReference(ctx,"stable-request-id","cred_recovered");err!=nil{t.Fatal(err)}
	records,err=reopened.Incomplete(ctx);if err!=nil{t.Fatal(err)}
	if len(records)!=1 || records[0].CredentialRef!="cred_recovered" || records[0].Phase!=ProvisioningPhaseHostPending{
		t.Fatalf("bound intent = %#v",records)
	}
	if err:=reopened.CompleteRequest(ctx,"stable-request-id");err!=nil{t.Fatal(err)}
	records,err=reopened.Incomplete(ctx);if err!=nil || len(records)!=0{t.Fatalf("completed intent remains: %#v (%v)",records,err)}
}
