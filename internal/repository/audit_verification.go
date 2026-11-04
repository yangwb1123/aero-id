package repository

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/domain"
)

// AuditVerificationRepository is independent of the frozen legacy ledger port.
type AuditVerificationRepository interface {
	VerifyPage(context.Context, domain.AuditVerificationScope, domain.AuditVerificationRequest) (*domain.AuditVerificationPage, error)
}

type auditVerificationRepo struct {
	db  *gorm.DB
	key []byte
}

func NewAuditVerificationRepository(db *gorm.DB, cfg AuditLedgerConfig) (AuditVerificationRepository, error) {
	if db == nil || strings.TrimSpace(cfg.SigningKey) == "" {
		return nil, ErrAuditVerificationUnavailable
	}
	return &auditVerificationRepo{db: db, key: []byte(cfg.SigningKey)}, nil
}

func (r *auditVerificationRepo) VerifyPage(ctx context.Context, scope domain.AuditVerificationScope,
	req domain.AuditVerificationRequest) (*domain.AuditVerificationPage, error) {
	if !scope.Valid() || !req.Valid() {
		return nil, ErrAuditVerificationInput
	}
	state, err := r.initialState(scope, req, time.Now())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var page *domain.AuditVerificationPage
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL statement_timeout = '2000ms'").Error; err != nil {
			return err
		}
		var readErr error
		page, readErr = r.readPage(tx, state)
		return readErr
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return page, nil
}

func (r *auditVerificationRepo) initialState(scope domain.AuditVerificationScope,
	req domain.AuditVerificationRequest, now time.Time) (auditVerificationCursor, error) {
	if req.Cursor != "" {
		state, err := decodeAuditVerificationCursor(r.key, req.Cursor, scope, now)
		if err != nil {
			return state, err
		}
		if req.Limit != 0 && req.Limit != state.Limit {
			return state, ErrAuditVerificationCursor
		}
		if req.Source != "" && (req.Source != state.Source || scope.Tenant+":"+req.Partition != state.Partition) {
			return state, ErrAuditVerificationCursor
		}
		return state, nil
	}
	limit := req.Limit
	if limit == 0 {
		limit = domain.AuditVerificationDefaultLimit
	}
	return auditVerificationCursor{Version: 1, Scope: scope, Source: req.Source, Partition: scope.Tenant + ":" + req.Partition,
		Limit: limit, Expires: now.Add(auditVerificationCursorTTL).Unix()}, nil
}

func (r *auditVerificationRepo) readPage(tx *gorm.DB, state auditVerificationCursor) (result *domain.AuditVerificationPage, resultErr error) {
	defer func() {
		if resultErr != nil {
			resultErr = auditVerificationFailure(state, resultErr)
		}
	}()
	if err := auditVerificationEndpoints(tx, &state); err != nil {
		return nil, err
	}
	page := &domain.AuditVerificationPage{Source: state.Source, Partition: state.Partition, Head: state.Head, Limit: state.Limit,
		Last: state.Last, VerifiedCount: state.Last.ChainSequence, Status: "in_progress"}
	if state.Head.ChainSequence == 0 {
		page.Complete = true
		page.Empty = true
		page.Status = "empty"
		return page, nil
	}
	rows, err := readAuditVerificationRows(tx, state)
	if err != nil {
		return nil, err
	}
	if err := r.verifyRows(page, &state, rows); err != nil {
		return nil, err
	}
	if page.Complete {
		return page, nil
	}
	page.NextCursor, err = encodeAuditVerificationCursor(r.key, state)
	return page, err
}

func (r *auditVerificationRepo) verifyRows(page *domain.AuditVerificationPage, state *auditVerificationCursor, rows []auditLedgerRow) error {
	if len(rows) == 0 {
		return ErrAuditVerificationIntegrity
	}
	page.PageStartSequence = state.Last.ChainSequence + 1
	for i := range rows {
		row := &rows[i]
		if _, _, err := verifyAuditVerificationRow(r.key, state.Last.RecordHash, state.Last.SignatureVersion, state.Last.ChainSequence+1, row); err != nil {
			return err
		}
		state.Last = auditVerificationHeadOf(row)
	}
	page.Last = state.Last
	page.PageCount = int64(len(rows))
	page.VerifiedCount = state.Last.ChainSequence
	page.Complete = page.Last.ChainSequence == page.Head.ChainSequence
	if page.Complete {
		if page.Last != page.Head {
			return ErrAuditVerificationIntegrity
		}
		page.Verified = true
		page.Status = "verified"
	} else if len(rows) != state.Limit {
		return ErrAuditVerificationIntegrity
	}
	return nil
}
