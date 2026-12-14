package consent

import (
	"time"

	"github.com/yourorg/hr-api/internal/pagination"
)

// AcceptConsentInput is POST /consents.
type AcceptConsentInput struct {
	Kind          string `json:"kind"          validate:"required,oneof=location"`
	PolicyVersion string `json:"policyVersion" validate:"required,min=1,max=40,printascii"`
}

// ConsentOutput is the latest acceptance of one kind.
type ConsentOutput struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"`
	PolicyVersion string    `json:"policyVersion"`
	AcceptedAt    time.Time `json:"acceptedAt"`
}

// MyConsentsOutput is GET /consents/me.
type MyConsentsOutput = pagination.ListOutput[ConsentOutput]

func toOutput(r Record) ConsentOutput {
	return ConsentOutput{ID: r.ID, Kind: r.Kind, PolicyVersion: r.PolicyVersion, AcceptedAt: r.AcceptedAt.UTC()}
}
