package app

import (
	"context"
	"reflect"
	"testing"

	"github.com/aero/aero-id/internal/config"
	"github.com/aero/aero-id/internal/service"
)

type auditVerificationAppPermission struct{}

func (auditVerificationAppPermission) HasPermission(context.Context, string, string) (bool, error) {
	return true, nil
}

func TestAuditVerificationCompositionConstructorAndFrozenPort(t *testing.T) {
	methods := reflect.TypeFor[service.AuditLedgerService]()
	if methods.NumMethod() != 4 {
		t.Fatalf("legacy ledger method set changed: %v", methods)
	}
	for _, name := range []string{"List", "Log", "Record", "VerifyChain"} {
		if _, ok := methods.MethodByName(name); !ok {
			t.Fatal(name)
		}
	}
	cfg := &config.Config{}
	cfg.AuditLedger.SigningKey = "test-only-key"
	if _, err := buildAuditVerificationService(serviceDependencies{cfg: cfg}, auditVerificationAppPermission{}); err == nil {
		t.Fatal("missing real database accepted")
	}
	// The old composition helper remains a compatibility-only constructor;
	// its Verify/Anchor semantics and method set are not upgraded implicitly.
	if buildAuditLedgerHandler(nil, nil, nil, nil, nil) == nil {
		t.Fatal("legacy handler construction changed")
	}
}
