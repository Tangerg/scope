package providerio

import (
	"errors"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/httpguard/restapi"
)

func Exchange[T any](request *resty.Request, method, path string, invalid error) (*T, error) {
	result, _, err := restapi.Exchange[T](request, method, path, invalid)
	if transport, ok := errors.AsType[*httpguard.TransportError](err); ok {
		return nil, errors.Join(request.Context().Err(), &diagnostic{cause: transport.Err})
	}
	return result, err
}

type diagnostic struct{ cause error }

func (d *diagnostic) Error() string { return d.cause.Error() }

func (d *diagnostic) Cause() error { return d.cause }
