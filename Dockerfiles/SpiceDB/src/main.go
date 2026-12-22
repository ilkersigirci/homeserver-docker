// Command authzen-spicedb serves the OpenID AuthZEN Authorization API 1.0 for
// SpiceDB, which has none of its own.
//
// https://openid.net/specs/authorization-api-1_0.html
//
// A subject, an action and a resource are a SpiceDB subject, permission and
// object of the same names, so the program knows nothing of the schema. It
// serves the Access Evaluation API and the Resource Search API.
//
// Settings:
//
//	SPICEDB_ENDPOINT  SpiceDB's gRPC address, such as spicedb:50051. It is
//	                  reached without TLS, inside the deployment's network.
//	SPICEDB_TOKEN     SpiceDB's preshared key, which also writes the schema
//	                  and the relationships. Keep it out of callers.
//	AUTHZEN_TOKEN     The bearer token of a caller. It asks and cannot write,
//	                  so it must be another value than SpiceDB's key.
//	-listen           The address to serve on. :8080 unless given.
//	-healthy=ADDRESS  Ask the program at the address whether it is up, and
//	                  exit: the container's health check.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json/v2"
	"errors"
	"flag"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/authzed/grpcutil"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

const (
	// Reserve one result from SpiceDB's default maximum for lookahead.
	pageLimit = 999
	// How long one request may take, SpiceDB's answer included.
	requestTime = 10 * time.Second
	// The largest request body that is read.
	requestBytes = 1 << 20
)

// The newest state, so a relationship counts as soon as it is written.
var newest = &v1.Consistency{Requirement: &v1.Consistency_FullyConsistent{FullyConsistent: true}}

// AuthZEN §§5, 6.1 and 8.5.1. A search ignores resource.id. Neither query
// uses properties or context as evidence of a grant.
type entity struct {
	Type       string         `json:"type"`
	ID         string         `json:"id"`
	Properties map[string]any `json:"properties,omitempty"`
}

type query struct {
	Subject entity `json:"subject"`
	Action  struct {
		Name       string         `json:"name"`
		Properties map[string]any `json:"properties"`
	} `json:"action"`
	Context map[string]any `json:"context"`
}

type evaluation struct {
	query
	Resource entity `json:"resource"`
}

type resourceSearch struct {
	query
	Resource struct {
		Type       string         `json:"type"`
		Properties map[string]any `json:"properties"`
	} `json:"resource"`
	Page struct {
		Token      string         `json:"token"`
		Limit      *int           `json:"limit"`
		Properties map[string]any `json:"properties"`
	} `json:"page"`
}

type searchResponse struct {
	Page struct {
		NextToken string `json:"next_token"`
	} `json:"page"`
	Results []entity `json:"results"`
}

func (q query) valid() bool {
	return q.Subject.Type != "" && q.Subject.ID != "" && q.Action.Name != ""
}

func (q resourceSearch) valid() bool {
	limit := q.Page.Limit
	return q.query.valid() && q.Resource.Type != "" &&
		(limit == nil || *limit > 0 || (*limit == 0 && q.Page.Token == ""))
}

func (q query) subject() *v1.SubjectReference {
	return &v1.SubjectReference{Object: &v1.ObjectReference{ObjectType: q.Subject.Type, ObjectId: q.Subject.ID}}
}

func representable(id string) bool {
	// A valid placeholder type isolates the ID check. SpiceDB reports errors
	// for the requested type separately. A wildcard names a set of subjects.
	ref := v1.ObjectReference{ObjectType: "object", ObjectId: id}
	return id != "*" && ref.Validate() == nil
}

func (q evaluation) evaluate(ctx context.Context, permissions v1.PermissionsServiceClient) (bool, error) {
	if !representable(q.Subject.ID) || !representable(q.Resource.ID) {
		return false, nil
	}
	answer, err := permissions.CheckPermission(ctx, &v1.CheckPermissionRequest{
		Consistency: newest,
		Resource:    &v1.ObjectReference{ObjectType: q.Resource.Type, ObjectId: q.Resource.ID},
		Permission:  q.Action.Name,
		Subject:     q.subject(),
	})
	return answer.GetPermissionship() == v1.CheckPermissionResponse_PERMISSIONSHIP_HAS_PERMISSION, err
}

func (q resourceSearch) search(ctx context.Context, permissions v1.PermissionsServiceClient) (searchResponse, error) {
	found := searchResponse{Results: []entity{}}
	limit := pageLimit
	if q.Page.Limit != nil {
		limit = min(limit, *q.Page.Limit)
	}
	if limit == 0 || !representable(q.Subject.ID) {
		return found, nil
	}
	lookup := &v1.LookupResourcesRequest{
		Consistency:        newest,
		ResourceObjectType: q.Resource.Type,
		Permission:         q.Action.Name,
		Subject:            q.subject(),
		OptionalLimit:      uint32(limit + 1),
	}
	if q.Page.Token != "" {
		lookup.OptionalCursor = &v1.Cursor{Token: q.Page.Token}
	}
	// Limited lookups can return the same resource along several paths.
	// Count distinct unconditional grants across all lookups for this page.
	// Look ahead by one such grant so a full last page ends with an empty
	// token (AuthZEN §8.2.2).
	seen := make(map[string]bool)
	for {
		stream, err := permissions.LookupResources(ctx, lookup)
		if err != nil {
			return found, err
		}
		after := lookup.OptionalCursor
		for range lookup.OptionalLimit {
			answer, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				return found, nil
			}
			if err != nil {
				return found, err
			}
			id := answer.GetResourceObjectId()
			if !seen[id] && answer.GetPermissionship() == v1.LookupPermissionship_LOOKUP_PERMISSIONSHIP_HAS_PERMISSION {
				if len(found.Results) == limit {
					found.Page.NextToken = after.GetToken()
					return found, nil
				}
				seen[id] = true
				found.Results = append(found.Results, entity{Type: q.Resource.Type, ID: id})
			}
			after = answer.GetAfterResultCursor()
		}
		lookup.OptionalCursor = after
	}
}

// SpiceDB uses FailedPrecondition for unknown types, bad cursors and
// unknown permissions. Only an unknown type means an empty search.
func unknownDefinition(err error) bool {
	for _, detail := range status.Convert(err).Details() {
		if info, ok := detail.(*errdetails.ErrorInfo); ok && info.Reason == v1.ErrorReason_ERROR_REASON_UNKNOWN_DEFINITION.String() {
			return true
		}
	}
	return false
}

func handler(permissions v1.PermissionsServiceClient, token string) http.Handler {
	want := []byte("Bearer " + token)
	routes := http.NewServeMux()
	routes.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	routes.HandleFunc("POST /access/v1/{operation...}", func(w http.ResponseWriter, r *http.Request) {
		if id := r.Header.Get("X-Request-ID"); id != "" {
			w.Header().Set("X-Request-ID", id)
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="authzen"`)
			http.Error(w, "A valid bearer token is required.", http.StatusUnauthorized)
			return
		}

		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			http.Error(w, "Expected application/json.", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestTime)
		defer cancel()
		body := http.MaxBytesReader(w, r.Body, requestBytes)
		var response any
		switch r.PathValue("operation") {
		case "evaluation":
			var q evaluation
			if json.UnmarshalRead(body, &q) != nil || !q.valid() || q.Resource.Type == "" || q.Resource.ID == "" {
				http.Error(w, "Invalid evaluation.", http.StatusBadRequest)
				return
			}
			var held bool
			held, err = q.evaluate(ctx, permissions)
			response = map[string]bool{"decision": held}
		case "search/resource":
			var q resourceSearch
			if json.UnmarshalRead(body, &q) != nil || !q.valid() {
				http.Error(w, "Invalid resource search.", http.StatusBadRequest)
				return
			}
			response, err = q.search(ctx, permissions)
			if err != nil && q.Page.Token == "" && unknownDefinition(err) {
				response, err = searchResponse{Results: []entity{}}, nil
			}
		case "evaluations", "search/subject", "search/action":
			http.Error(w, "Unsupported operation.", http.StatusNotImplemented)
			return
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			switch status.Code(err) {
			case codes.InvalidArgument, codes.FailedPrecondition:
				http.Error(w, "Invalid question or page token.", http.StatusBadRequest)
			default:
				log.Printf("SpiceDB did not answer: %v", err)
				http.Error(w, "Authorization unavailable.", http.StatusInternalServerError)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, response)
	})
	return routes
}

// connect reaches SpiceDB's gRPC API, and sends the token with every call.
func connect(endpoint, token string) (*grpc.ClientConn, error) {
	return grpc.NewClient(endpoint,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpcutil.WithInsecureBearerToken(token))
}

func required(name string) string {
	value := os.Getenv(name)
	if value == "" {
		log.Fatalf("%s is not set", name)
	}
	return value
}

func main() {
	listen := flag.String("listen", ":8080", "the address to serve on")
	healthy := flag.String("healthy", "", "ask the server at this address whether it is up, and exit: a container's health check")
	flag.Parse()
	if *healthy != "" {
		response, err := (&http.Client{Timeout: 3 * time.Second}).Get("http://" + *healthy + "/health")
		if err != nil || response.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}

	endpoint, key, token := required("SPICEDB_ENDPOINT"), required("SPICEDB_TOKEN"), required("AUTHZEN_TOKEN")
	if token == key {
		// A service that asks would hold the key that rewrites what it is told.
		log.Fatal("AUTHZEN_TOKEN is SpiceDB's key: give the callers a token of their own")
	}
	connection, err := connect(endpoint, key)
	if err != nil {
		log.Fatalf("SPICEDB_ENDPOINT: %v", err)
	}
	defer connection.Close()

	serving := &http.Server{
		Addr:              *listen,
		Handler:           handler(v1.NewPermissionsServiceClient(connection), token),
		ReadHeaderTimeout: requestTime,
		ReadTimeout:       requestTime,
		WriteTimeout:      2 * requestTime,
	}

	// When told to stop, the requests already here are answered first.
	stop, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		<-stop.Done()
		ending, cancel := context.WithTimeout(context.Background(), requestTime)
		defer cancel()
		_ = serving.Shutdown(ending)
	}()
	log.Printf("Serving the AuthZEN API on %s for SpiceDB at %s", *listen, endpoint)
	if err := serving.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-ended
}
