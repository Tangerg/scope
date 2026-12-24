package providerio

import (
	"errors"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/httpguard/restapi"
)

func Exchange[T any](request *resty.Request, method, path string, invalid error) (*T, error) {
	result, _, err := restapi.Exchange[T](request, method, path, invalid)
	if exchange, ok := errors.AsType[exchangeError](err); ok && exchange.Unwrap() != nil {
		return nil, &diagnostic{cause: err, ended: request.Context().Err()}
	}
	return result, err
}

type exchangeError interface {
	error
	Sent() bool
	Unwrap() error
}

type diagnostic struct{ cause, ended error }

func (d *diagnostic) Error() string { return d.cause.Error() }

func (d *diagnostic) Unwrap() error { return d.ended }

func (d *diagnostic) Cause() error { return d.cause }
