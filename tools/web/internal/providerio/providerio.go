// Package providerio applies the web tool contract to the REST exchange the
// provider modules share. A transport or response reader cannot establish a
// provider's Tool outcome, so its failure stays diagnostic.
package providerio

import (
	"errors"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/httpguard/restapi"
)

// Exchange is [restapi.Exchange] for a web provider. A transport or
// response-reading failure is exposed only through Cause() error, and only the
// current request's cancellation remains observable through errors.Is. Status
// and decoding failures keep their structured chain.
func Exchange(request *resty.Request, method, path string, result any) error {
	err := restapi.Exchange(request, method, path, result)
	if transport, ok := errors.AsType[*restapi.TransportError](err); ok {
		return errors.Join(request.Context().Err(), &diagnostic{cause: transport.Err})
	}
	return err
}

type diagnostic struct{ cause error }

func (d *diagnostic) Error() string { return d.cause.Error() }

func (d *diagnostic) Cause() error { return d.cause }
