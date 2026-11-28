package payments

import (
	"context"
	"fmt"
)

// UnavailableProvider rejects payments when configuration selected no valid provider.
type UnavailableProvider struct {
	name string
}

// NewUnavailableProvider creates a fail-closed payment provider.
func NewUnavailableProvider(name string) *UnavailableProvider {
	return &UnavailableProvider{name: name}
}

func (p *UnavailableProvider) CreatePayment(context.Context, PaymentParams) (*PaymentResult, error) {
	return nil, fmt.Errorf("payment provider %q is unavailable", p.name)
}

func (p *UnavailableProvider) VerifyPayment(context.Context, string) (bool, error) {
	return false, fmt.Errorf("payment provider %q is unavailable", p.name)
}
