package registry

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const (
	sqliteEvidenceSkillRef = "evidence-review@ecom-x"
	sqliteEvidenceVersion  = "1.0.0"
)

func newSQLiteEvidenceStore(t *testing.T) *sqliteRegistry {
	t.Helper()
	db, err := OpenSQLiteDB(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLiteDB: %v", err)
	}
	reg, err := NewSQLiteOn(db)
	if err != nil {
		db.Close()
		t.Fatalf("NewSQLiteOn: %v", err)
	}
	store := reg.(*sqliteRegistry)
	t.Cleanup(func() { store.Close() })
	return store
}

func seedSQLiteEvidenceVersion(t *testing.T, store *sqliteRegistry, status skillpkg.Status) {
	t.Helper()
	if _, err := store.db.Exec(
		`INSERT INTO skill (skill_ref, site) VALUES (?, ?)`,
		sqliteEvidenceSkillRef, "ecom-x.example",
	); err != nil {
		t.Fatalf("insert skill: %v", err)
	}
	if _, err := store.db.Exec(
		`INSERT INTO skill_version (skill_ref, version, status, diff_from_prev, document)
		 VALUES (?, ?, ?, ?, ?)`,
		sqliteEvidenceSkillRef, sqliteEvidenceVersion, string(status), `{}`, `{}`,
	); err != nil {
		t.Fatalf("insert skill version: %v", err)
	}
}

func sqliteEvidenceColumns(t *testing.T, store *sqliteRegistry) (string, sql.NullString, sql.NullInt64, sql.NullString, sql.NullString) {
	t.Helper()
	var (
		status     string
		runRef     sql.NullString
		assertions sql.NullInt64
		summary    sql.NullString
		recordedAt sql.NullString
	)
	if err := store.db.QueryRow(
		`SELECT status, evidence_run_ref, evidence_all_assertions, evidence_summary, evidence_recorded_at
		   FROM skill_version WHERE skill_ref = ? AND version = ?`,
		sqliteEvidenceSkillRef, sqliteEvidenceVersion,
	).Scan(&status, &runRef, &assertions, &summary, &recordedAt); err != nil {
		t.Fatalf("scan raw evidence columns: %v", err)
	}
	return status, runRef, assertions, summary, recordedAt
}

func TestSQLiteEvidenceOldNullRowsRemainAbsent(t *testing.T) {
	store := newSQLiteEvidenceStore(t)
	seedSQLiteEvidenceVersion(t, store, skillpkg.StatusPublished)

	got, err := store.GetVersion(context.Background(), sqliteEvidenceSkillRef, sqliteEvidenceVersion)
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	if got.Evidence != nil {
		t.Fatalf("old published row evidence = %+v, want nil", got.Evidence)
	}

	versions, err := store.ListVersions(context.Background(), sqliteEvidenceSkillRef)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 1 || versions[0].Evidence != nil {
		t.Fatalf("ListVersions old row = %+v, want one version with nil evidence", versions)
	}
}

func TestSQLitePublishPersistsFixedEvidenceAndDeprecatedRetains(t *testing.T) {
	store := newSQLiteEvidenceStore(t)
	seedSQLiteEvidenceVersion(t, store, skillpkg.StatusTrialing)
	ctx := context.Background()
	before := time.Now().UTC()

	evidence := &ShadowReplayEvidence{
		RunRef:        "run-shadow-safe-001",
		AllAssertions: true,
		Summary:       "Authorization: Bearer caller-free-text-must-not-persist",
	}
	if err := store.TransitionStatus(ctx, sqliteEvidenceSkillRef, sqliteEvidenceVersion, skillpkg.StatusPublished, evidence); err != nil {
		t.Fatalf("publish: %v", err)
	}

	got, err := store.GetVersion(ctx, sqliteEvidenceSkillRef, sqliteEvidenceVersion)
	if err != nil {
		t.Fatalf("GetVersion after publish: %v", err)
	}
	if got.Evidence == nil {
		t.Fatal("published evidence = nil")
	}
	if got.Evidence.RunRef != evidence.RunRef || !got.Evidence.AllAssertions || got.Evidence.Summary != "ALL_ASSERTIONS_PASSED" {
		t.Errorf("published evidence = %+v, want fixed safe summary", got.Evidence)
	}
	if got.Evidence.RecordedAt.Location() != time.UTC || got.Evidence.RecordedAt.Before(before) || got.Evidence.RecordedAt.After(time.Now().UTC()) {
		t.Errorf("RecordedAt = %v, want current UTC timestamp", got.Evidence.RecordedAt)
	}

	status, runRef, assertions, summary, recordedAt := sqliteEvidenceColumns(t, store)
	if status != string(skillpkg.StatusPublished) || runRef.String != evidence.RunRef || assertions.Int64 != 1 || summary.String != "ALL_ASSERTIONS_PASSED" {
		t.Errorf("raw published row = status=%s run=%v assertions=%v summary=%v", status, runRef, assertions, summary)
	}
	if !recordedAt.Valid || !strings.HasSuffix(recordedAt.String, "Z") {
		t.Errorf("evidence_recorded_at = %q, want RFC3339Nano UTC", recordedAt.String)
	}
	if parsed, err := time.Parse(time.RFC3339Nano, recordedAt.String); err != nil || parsed.Location() != time.UTC {
		t.Errorf("evidence_recorded_at parse = (%v, %v), want UTC RFC3339Nano", parsed, err)
	}
	if strings.Contains(summary.String, "Bearer") || strings.Contains(summary.String, "caller-free-text") {
		t.Fatalf("caller free text persisted in evidence_summary: %q", summary.String)
	}

	if err := store.TransitionStatus(ctx, sqliteEvidenceSkillRef, sqliteEvidenceVersion, skillpkg.StatusDeprecated, nil); err != nil {
		t.Fatalf("deprecate: %v", err)
	}
	deprecated, err := store.GetVersion(ctx, sqliteEvidenceSkillRef, sqliteEvidenceVersion)
	if err != nil {
		t.Fatalf("GetVersion after deprecate: %v", err)
	}
	if deprecated.Status != skillpkg.StatusDeprecated || deprecated.Evidence == nil || *deprecated.Evidence != *got.Evidence {
		t.Errorf("deprecated version = %+v, want original evidence retained", deprecated)
	}

	versions, err := store.ListVersions(ctx, sqliteEvidenceSkillRef)
	if err != nil {
		t.Fatalf("ListVersions after deprecate: %v", err)
	}
	if len(versions) != 1 || versions[0].Evidence == nil || *versions[0].Evidence != *got.Evidence {
		t.Fatalf("ListVersions deprecated evidence = %+v, want retained evidence", versions)
	}
}

func TestSQLiteRejectedPublishDoesNotPersistEvidence(t *testing.T) {
	cases := []struct {
		name       string
		from       skillpkg.Status
		evidence   *ShadowReplayEvidence
		wantErr    error
		wantStatus skillpkg.Status
	}{
		{
			name:       "missing evidence",
			from:       skillpkg.StatusTrialing,
			wantErr:    ErrEvidenceRequired,
			wantStatus: skillpkg.StatusTrialing,
		},
		{
			name:       "empty run ref",
			from:       skillpkg.StatusTrialing,
			evidence:   &ShadowReplayEvidence{AllAssertions: true, Summary: "ignored"},
			wantErr:    ErrEvidenceRequired,
			wantStatus: skillpkg.StatusTrialing,
		},
		{
			name:       "unsafe run ref",
			from:       skillpkg.StatusTrialing,
			evidence:   &ShadowReplayEvidence{RunRef: "Bearer secret", AllAssertions: true},
			wantErr:    ErrEvidenceRequired,
			wantStatus: skillpkg.StatusTrialing,
		},
		{
			name:       "failed assertions",
			from:       skillpkg.StatusTrialing,
			evidence:   &ShadowReplayEvidence{RunRef: "run-failed", AllAssertions: false, Summary: "secret failure text"},
			wantErr:    ErrEvidenceFailed,
			wantStatus: skillpkg.StatusTrialing,
		},
		{
			name:       "illegal draft jump",
			from:       skillpkg.StatusDraft,
			evidence:   &ShadowReplayEvidence{RunRef: "run-skipped", AllAssertions: true, Summary: "ignored"},
			wantErr:    ErrIllegalTransition,
			wantStatus: skillpkg.StatusDraft,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newSQLiteEvidenceStore(t)
			seedSQLiteEvidenceVersion(t, store, tc.from)
			err := store.TransitionStatus(
				context.Background(), sqliteEvidenceSkillRef, sqliteEvidenceVersion,
				skillpkg.StatusPublished, tc.evidence,
			)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("TransitionStatus err = %v, want %v", err, tc.wantErr)
			}
			status, runRef, assertions, summary, recordedAt := sqliteEvidenceColumns(t, store)
			if status != string(tc.wantStatus) {
				t.Errorf("status after rejected publish = %s, want %s", status, tc.wantStatus)
			}
			if runRef.Valid || assertions.Valid || summary.Valid || recordedAt.Valid {
				t.Fatalf("rejected publish persisted evidence: %v %v %v %v", runRef, assertions, summary, recordedAt)
			}
		})
	}
}

func TestSQLitePublishEvidenceWriteFailureRollsBackStatus(t *testing.T) {
	store := newSQLiteEvidenceStore(t)
	seedSQLiteEvidenceVersion(t, store, skillpkg.StatusTrialing)
	if _, err := store.db.Exec(`CREATE TRIGGER inject_evidence_failure
		BEFORE UPDATE OF evidence_run_ref ON skill_version
		BEGIN
			SELECT RAISE(ABORT, 'injected evidence write failure');
		END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	err := store.TransitionStatus(context.Background(), sqliteEvidenceSkillRef, sqliteEvidenceVersion,
		skillpkg.StatusPublished, &ShadowReplayEvidence{RunRef: "run-ok", AllAssertions: true})
	if err == nil {
		t.Fatal("publish with injected evidence write failure succeeded")
	}
	status, runRef, assertions, summary, recordedAt := sqliteEvidenceColumns(t, store)
	if status != string(skillpkg.StatusTrialing) {
		t.Errorf("status after evidence write failure = %s, want trialing", status)
	}
	if runRef.Valid || assertions.Valid || summary.Valid || recordedAt.Valid {
		t.Fatalf("evidence write failure left partial columns: %v %v %v %v", runRef, assertions, summary, recordedAt)
	}
}

func TestSQLiteTransitionRowsAffectedProtectsConcurrentChange(t *testing.T) {
	store := newSQLiteEvidenceStore(t)
	seedSQLiteEvidenceVersion(t, store, skillpkg.StatusTrialing)
	// RAISE(IGNORE) 模拟条件 UPDATE 已不再拥有目标行；必须检查
	// RowsAffected，避免把零行更新误报为迁移成功。
	if _, err := store.db.Exec(`CREATE TRIGGER ignore_status_update
		BEFORE UPDATE OF status ON skill_version
		BEGIN
			SELECT RAISE(IGNORE);
		END`); err != nil {
		t.Fatalf("create ignore trigger: %v", err)
	}

	err := store.TransitionStatus(context.Background(), sqliteEvidenceSkillRef, sqliteEvidenceVersion,
		skillpkg.StatusDraft, nil)
	if !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("RowsAffected=0 err = %v, want ErrIllegalTransition", err)
	}
	status, _, _, _, _ := sqliteEvidenceColumns(t, store)
	if status != string(skillpkg.StatusTrialing) {
		t.Errorf("status after ignored conditional update = %s, want trialing", status)
	}
}

func TestSQLiteEvidenceScanRejectsUnsafeStoredSummary(t *testing.T) {
	store := newSQLiteEvidenceStore(t)
	seedSQLiteEvidenceVersion(t, store, skillpkg.StatusPublished)
	if _, err := store.db.Exec(
		`UPDATE skill_version
		    SET evidence_run_ref = ?, evidence_all_assertions = 1,
		        evidence_summary = ?, evidence_recorded_at = ?
		  WHERE skill_ref = ? AND version = ?`,
		"run-corrupt", "Authorization: Bearer should-not-escape",
		time.Now().UTC().Format(time.RFC3339Nano), sqliteEvidenceSkillRef, sqliteEvidenceVersion,
	); err != nil {
		t.Fatalf("inject unsafe stored summary: %v", err)
	}

	_, err := store.GetVersion(context.Background(), sqliteEvidenceSkillRef, sqliteEvidenceVersion)
	if err == nil {
		t.Fatal("GetVersion accepted unsafe stored evidence summary")
	}
	if strings.Contains(err.Error(), "Bearer") || strings.Contains(err.Error(), "Authorization") {
		t.Fatalf("GetVersion leaked unsafe stored summary in error: %v", err)
	}
}
