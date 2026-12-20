package pinecone

import (
	"errors"
	"net"
	"sync/atomic"
	"testing"

	pineconesdk "github.com/pinecone-io/go-pinecone/v8/pinecone"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func TestNativeSDKConditionalDeleteWire(t *testing.T) {
	descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName("VectorService.Delete")
	if err != nil {
		t.Fatal(err)
	}
	deletion := descriptor.(protoreflect.MethodDescriptor)
	selection, err := nativeFilter(filter.EQ("value", "alpha"))
	if err != nil {
		t.Fatal(err)
	}
	var received atomic.Int32
	server := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		request := dynamicpb.NewMessage(deletion.Input())
		if receiveErr := stream.RecvMsg(request); receiveErr != nil {
			return receiveErr
		}
		received.Add(1)
		method, _ := grpc.MethodFromServerStream(stream)
		version := metadata.ValueFromIncomingContext(stream.Context(), "x-pinecone-api-version")
		if method != "/VectorService/Delete" || len(version) != 1 || version[0] != nativeAPIVersion {
			t.Errorf("unexpected native deletion: %s, API %q", method, version)
		}
		fields := request.Descriptor().Fields()
		if request.Get(fields.ByName("namespace")).String() != "fixture" ||
			request.Has(fields.ByName("ids")) || request.Get(fields.ByName("delete_all")).Bool() ||
			!proto.Equal(selection, request.Get(fields.ByName("filter")).Message().Interface()) {
			t.Errorf("unexpected deletion request: %v", request)
		}
		return stream.SendMsg(dynamicpb.NewMessage(deletion.Output()))
	}))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if serveErr := <-done; serveErr != nil && !errors.Is(serveErr, grpc.ErrServerStopped) {
			t.Error(serveErr)
		}
	})
	client, err := pineconesdk.NewClient(pineconesdk.NewClientParams{ApiKey: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	connection, err := client.Index(pineconesdk.NewIndexConnParams{Host: "http://" + listener.Addr().String(), Namespace: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := connection.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if err = connection.DeleteVectorsByFilter(t.Context(), selection); err != nil {
		t.Fatal(err)
	}
	if got := received.Load(); got != 1 {
		t.Fatalf("got %d deletion requests, want 1", got)
	}
}
