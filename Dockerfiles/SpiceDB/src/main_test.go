package main

// The tests ask the API as a service does, over HTTP, with this image's own
// SpiceDB behind it: the binary SPICEDB_BIN names, or `spicedb` on PATH.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"google.golang.org/grpc"
)

// SpiceDB's preshared key, and the token of a caller of the API under test.
const (
	key   = "test-key"
	asker = "test-asker"
)

const schema = `
caveat on_weekdays(weekday bool) {
	weekday
}

definition user {}

definition team {
	relation member: user
}

definition document {
	relation viewer: user | user with on_weekdays | team#member
	permission view = viewer
}
`

// Ada views five documents, Bob one through his team, and Cy one only on
// weekdays, which no question here says it is.
var relationships = []*v1.Relationship{
	related("document:draft1", "viewer", "user:ada"),
	related("document:draft2", "viewer", "user:ada"),
	related("document:draft3", "viewer", "user:ada"),
	related("document:draft4", "viewer", "user:ada"),
	related("document:plan", "viewer", "user:ada"),
	related("document:plan", "viewer", "user:core/bot"),
	related("document:plan", "viewer", "user:a_b|c-d=e+f"),
	related("document:plan", "viewer", "user:"+strings.Repeat("x", 1024)),
	onWeekdays(related("document:rota", "viewer", "user:ada")),
	onWeekdays(related("document:changes", "viewer", "user:ada")),
	related("document:plan", "viewer", "team:core#member"),
	related("team:core", "member", "user:bob"),
	onWeekdays(related("document:rota", "viewer", "user:cy")),
}

var (
	api     string // The AuthZEN API under test.
	gateway string // SpiceDB's own HTTP API, which the removal check asks.
)

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	grpcAddress, httpAddress := freeAddress(), freeAddress()
	engine := exec.Command(spicedbBinary(), "serve",
		"--datastore-engine=memory", "--grpc-preshared-key="+key,
		"--grpc-addr="+grpcAddress, "--http-enabled", "--http-addr="+httpAddress,
		"--metrics-enabled=false", "--telemetry-endpoint=", "--skip-release-check", "--log-level=error")
	engine.Stdout, engine.Stderr = os.Stderr, os.Stderr
	if err := engine.Start(); err != nil {
		log.Printf("SpiceDB did not start: %v", err)
		return 1
	}
	defer func() {
		_ = engine.Process.Kill()
		_ = engine.Wait()
	}()

	connection, err := connect(grpcAddress, key)
	if err != nil {
		log.Print(err)
		return 1
	}
	defer connection.Close()
	if err := fill(connection); err != nil {
		log.Print(err)
		return 1
	}
	front := httptest.NewServer(handler(v1.NewPermissionsServiceClient(connection), asker))
	defer front.Close()
	api, gateway = front.URL, "http://"+httpAddress
	return m.Run()
}

func spicedbBinary() string {
	if named := os.Getenv("SPICEDB_BIN"); named != "" {
		return named
	}
	return "spicedb"
}

func freeAddress() string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

// fill writes the schema, as soon as SpiceDB takes it, and the relationships.
func fill(connection *grpc.ClientConn) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for {
		_, err := v1.NewSchemaServiceClient(connection).WriteSchema(ctx, &v1.WriteSchemaRequest{Schema: schema})
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return fmt.Errorf("SpiceDB did not take the schema: %w", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	var updates []*v1.RelationshipUpdate
	for _, relationship := range relationships {
		updates = append(updates, &v1.RelationshipUpdate{
			Operation:    v1.RelationshipUpdate_OPERATION_TOUCH,
			Relationship: relationship,
		})
	}
	_, err := v1.NewPermissionsServiceClient(connection).WriteRelationships(ctx, &v1.WriteRelationshipsRequest{Updates: updates})
	return err
}

// related reads "type:id" on both sides, and "type:id#relation" for a subject set.
func related(resource, relation, subject string) *v1.Relationship {
	object := func(named string) *v1.ObjectReference {
		kind, id, _ := strings.Cut(named, ":")
		return &v1.ObjectReference{ObjectType: kind, ObjectId: id}
	}
	subject, subjectRelation, _ := strings.Cut(subject, "#")
	return &v1.Relationship{
		Resource: object(resource),
		Relation: relation,
		Subject:  &v1.SubjectReference{Object: object(subject), OptionalRelation: subjectRelation},
	}
}

func onWeekdays(relationship *v1.Relationship) *v1.Relationship {
	relationship.OptionalCaveat = &v1.ContextualizedCaveat{CaveatName: "on_weekdays"}
	return relationship
}

type object = map[string]any

// question is an Access Evaluation, or a Resource Search without a resource id.
func question(user, action, kind, id string) object {
	resource := object{"type": kind}
	if id != "" {
		resource["id"] = id
	}
	return object{
		"subject":  object{"type": "user", "id": user},
		"action":   object{"name": action},
		"resource": resource,
	}
}

// ask posts the body, as JSON unless it is text, and returns the status and
// the answer when that is a JSON object.
func ask(t *testing.T, base, path, token string, body any) (int, object) {
	t.Helper()
	sent, isText := body.(string)
	if !isText {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		sent = string(encoded)
	}
	request, err := http.NewRequest(http.MethodPost, base+path, bytes.NewBufferString(sent))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Request-ID", "test-id")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if base != gateway {
		if response.Header.Get("X-Request-ID") != "test-id" {
			t.Errorf("missing or incorrect request id on %d", response.StatusCode)
		}
		if response.StatusCode == http.StatusUnauthorized && !strings.HasPrefix(response.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Error("missing bearer challenge")
		}
		if response.StatusCode == http.StatusOK && response.Header.Get("Content-Type") != "application/json" {
			t.Error("expected application/json")
		}
	}
	var answer object
	_ = json.NewDecoder(response.Body).Decode(&answer)
	return response.StatusCode, answer
}

func TestAnEvaluationIsSpiceDBsCheck(t *testing.T) {
	for _, asked := range []struct {
		user, document string
		decision       bool
		why            string
	}{
		{"ada", "plan", true, "a viewer"},
		{"bob", "plan", true, "a viewer through the team"},
		{"eve", "plan", false, "nobody's viewer"},
		{"ada", "rota", false, "a viewer of other documents"},
		{"core/bot", "plan", true, "a viewer with a slash in the id"},
		{"a_b|c-d=e+f", "plan", true, "a viewer with punctuation in the id"},
		{strings.Repeat("x", 1024), "plan", true, "a viewer with a long id"},
		{"cy", "rota", false, "a viewer only under a caveat that is not met"},
		{"ada", "nothing", false, "asking about a document that does not exist"},
	} {
		status, answer := ask(t, api, "/access/v1/evaluation", asker, question(asked.user, "view", "document", asked.document))
		if status != http.StatusOK || answer["decision"] != asked.decision {
			t.Errorf("%s, %s, on %s: %d %v, not the decision %t", asked.user, asked.why, asked.document, status, answer, asked.decision)
		}
	}
}

// found reads a search to its last page, and returns the ids and the pages' sizes.
func found(t *testing.T, user string, limit int) (ids []string, pages []int) {
	t.Helper()
	search := question(user, "view", "document", "")
	if limit > 0 {
		search["page"] = object{"limit": limit}
	}
	for range 100 {
		status, answer := ask(t, api, "/access/v1/search/resource", asker, search)
		results, isList := answer["results"].([]any)
		page, hasPage := answer["page"].(object)
		if status != http.StatusOK || !isList || !hasPage {
			t.Fatalf("a search by %s: %d %v", user, status, answer)
		}
		for _, result := range results {
			if result.(object)["type"] != "document" {
				t.Fatalf("not a document: %v", result)
			}
			ids = append(ids, result.(object)["id"].(string))
		}
		pages = append(pages, len(results))
		token, ok := page["next_token"].(string)
		if !ok {
			t.Fatalf("missing or invalid next_token: %v", page)
		}
		if token == "" {
			slices.Sort(ids)
			return ids, pages
		}
		search["page"] = object{"limit": limit, "token": token}
	}
	t.Fatalf("the search by %s has no last page", user)
	return nil, nil
}

func TestASearchIsSpiceDBsLookupInPages(t *testing.T) {
	all := []string{"draft1", "draft2", "draft3", "draft4", "plan"}
	if ids, pages := found(t, "ada", 0); !slices.Equal(ids, all) || len(pages) != 1 {
		t.Errorf("without a limit: %v in pages of %v", ids, pages)
	}
	if ids, pages := found(t, "ada", 2); !slices.Equal(ids, all) || !slices.Equal(pages, []int{2, 2, 1}) {
		t.Errorf("two at a time: %v in pages of %v", ids, pages)
	}
	if ids, pages := found(t, "ada", 1); !slices.Equal(ids, all) || !slices.Equal(pages, []int{1, 1, 1, 1, 1}) {
		t.Errorf("a full last page must end the search: %v in pages of %v", ids, pages)
	}
	if ids, _ := found(t, "bob", 2); !slices.Equal(ids, []string{"plan"}) {
		t.Errorf("through the team: %v", ids)
	}
	for _, user := range []string{"eve", "cy"} {
		if ids, _ := found(t, user, 0); len(ids) != 0 {
			t.Errorf("%s finds %v", user, ids)
		}
	}
}

func TestUnknownFieldsAreIgnored(t *testing.T) {
	eval := question("ada", "view", "document", "plan")
	eval["page"] = "not part of an evaluation"
	if code, answer := ask(t, api, "/access/v1/evaluation", asker, eval); code != http.StatusOK || answer["decision"] != true {
		t.Errorf("evaluation with an extra field: %d %v", code, answer)
	}

	search := question("bob", "view", "document", "ignored")
	search["resource"].(object)["id"] = 42
	search["extension"] = true
	search["subject"].(object)["ID"] = "eve"
	search["page"] = object{"limit": 1}
	status, answer := ask(t, api, "/access/v1/search/resource", asker, search)
	results, ok := answer["results"].([]any)
	if status != http.StatusOK || !ok || len(results) != 1 || results[0].(object)["id"] != "plan" {
		t.Fatalf("Bob's search: %d %v", status, answer)
	}
}

func TestSearchLimitAndContinuation(t *testing.T) {
	const path = "/access/v1/search/resource"
	search := question("ada", "view", "document", "")
	search["page"] = object{"limit": -1}
	if status, _ := ask(t, api, path, asker, search); status != http.StatusBadRequest {
		t.Errorf("negative limit returned %d", status)
	}
	search["page"] = object{"limit": 0}
	if status, answer := ask(t, api, path, asker, search); status != http.StatusOK || len(answer["results"].([]any)) != 0 || answer["page"].(object)["next_token"] != "" {
		t.Errorf("zero limit: %d %v", status, answer)
	}
	search["page"] = object{"limit": 1}
	status, answer := ask(t, api, path, asker, search)
	if status != http.StatusOK {
		t.Fatalf("first page: %d %v", status, answer)
	}
	token := answer["page"].(object)["next_token"]
	search["page"] = object{"limit": 2, "token": token}
	if status, _ := ask(t, api, path, asker, search); status != http.StatusBadRequest {
		t.Errorf("changed page limit returned %d", status)
	}
	search["page"] = object{"limit": 1, "token": token}
	search["subject"] = object{"type": "user", "id": "bob"}
	if status, _ := ask(t, api, path, asker, search); status != http.StatusBadRequest {
		t.Errorf("changed subject returned %d", status)
	}
}

func TestWrongContentType(t *testing.T) {
	body, _ := json.Marshal(question("ada", "view", "document", "plan"))
	request, err := http.NewRequest(http.MethodPost, api+"/access/v1/evaluation", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+asker)
	request.Header.Set("Content-Type", "text/plain")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Errorf("text/plain returned %d", response.StatusCode)
	}
}

func TestWhatIsNotAQuestionGetsNoDecision(t *testing.T) {
	evaluation := question("ada", "view", "document", "plan")
	encoded, _ := json.Marshal(evaluation)
	without := func(part string) object {
		changed := question("ada", "view", "document", "plan")
		delete(changed, part)
		return changed
	}
	for _, sent := range []struct {
		why, path, token string
		body             any
		status           int
	}{
		{"no token", "/access/v1/evaluation", "", evaluation, http.StatusUnauthorized},
		{"another token", "/access/v1/evaluation", "another", evaluation, http.StatusUnauthorized},
		{"SpiceDB's key, which is not a caller's", "/access/v1/evaluation", key, evaluation, http.StatusUnauthorized},
		{"no token for a search", "/access/v1/search/resource", "", question("ada", "view", "document", ""), http.StatusUnauthorized},
		{"an action the schema lacks", "/access/v1/evaluation", asker, question("ada", "shred", "document", "plan"), http.StatusBadRequest},
		{"a type the schema lacks", "/access/v1/evaluation", asker, question("ada", "view", "folder", "plan"), http.StatusBadRequest},
		{"an action the schema lacks, in a search", "/access/v1/search/resource", asker, question("ada", "shred", "document", ""), http.StatusBadRequest},
		{"no resource id", "/access/v1/evaluation", asker, question("ada", "view", "document", ""), http.StatusBadRequest},
		{"no subject", "/access/v1/evaluation", asker, without("subject"), http.StatusBadRequest},
		{"no action", "/access/v1/evaluation", asker, without("action"), http.StatusBadRequest},
		{"a page token that is none of SpiceDB's", "/access/v1/search/resource", asker,
			object{"subject": object{"type": "user", "id": "ada"}, "action": object{"name": "view"}, "resource": object{"type": "document"}, "page": object{"token": "none"}},
			http.StatusBadRequest},
		{"no JSON", "/access/v1/evaluation", asker, "{", http.StatusBadRequest},
		{"trailing JSON", "/access/v1/evaluation", asker, string(encoded) + "{}", http.StatusBadRequest},
		{"duplicate key", "/access/v1/evaluation", asker, `{"subject":{},` + string(encoded[1:]), http.StatusBadRequest},
		{"more than the largest body", "/access/v1/evaluation", asker,
			object{"subject": object{"type": "user", "id": "ada"}, "action": object{"name": "view"}, "resource": object{"type": "document", "id": "plan"}, "context": object{"padding": strings.Repeat("x", requestBytes)}},
			http.StatusBadRequest},
		{"several evaluations at once", "/access/v1/evaluations", asker, object{"evaluations": []object{evaluation}}, http.StatusNotImplemented},
		{"a subject search", "/access/v1/search/subject", asker, evaluation, http.StatusNotImplemented},
		{"an action search", "/access/v1/search/action", asker, evaluation, http.StatusNotImplemented},
	} {
		status, answer := ask(t, api, sent.path, sent.token, sent.body)
		if _, decided := answer["decision"]; status != sent.status || decided {
			t.Errorf("%s: %d %v, not %d", sent.why, status, answer, sent.status)
		}
	}
	// Under the largest body, the question that was refused for its size is answered.
	evaluation["context"] = object{"padding": strings.Repeat("x", requestBytes/2)}
	if status, answer := ask(t, api, "/access/v1/evaluation", asker, evaluation); status != http.StatusOK || answer["decision"] != true {
		t.Errorf("half the largest body: %d %v, not the decision true", status, answer)
	}
}

func TestAnIDSpiceDBCannotHoldHasNoPermission(t *testing.T) {
	for _, id := range []string{"*", "ada@example.com", "a.b", "a b", "ü", "a:b", "a#b", strings.Repeat("x", 1025)} {
		for _, asked := range []object{question(id, "view", "document", "plan"), question("ada", "view", "document", id)} {
			if code, answer := ask(t, api, "/access/v1/evaluation", asker, asked); code != http.StatusOK || answer["decision"] != false {
				t.Errorf("the id %.20q: %d %v, not the decision false", id, code, answer)
			}
		}
		if ids, _ := found(t, id, 0); len(ids) != 0 {
			t.Errorf("the id %.20q finds %v", id, ids)
		}
	}
}

func TestEngineFailureGivesNoDecision(t *testing.T) {
	connection, err := connect("127.0.0.1:0", key)
	if err != nil {
		t.Fatal(err)
	}
	connection.Close()
	front := httptest.NewServer(handler(v1.NewPermissionsServiceClient(connection), asker))
	defer front.Close()
	for _, op := range []string{"evaluation", "search/resource"} {
		code, answer := ask(t, front.URL, "/access/v1/"+op, asker, question("ada", "view", "document", "plan"))
		if code != http.StatusInternalServerError || answer != nil {
			t.Errorf("unavailable engine: %d %v", code, answer)
		}
	}
}

func TestHealthNeedsNoToken(t *testing.T) {
	response, err := http.Get(api + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("health: %d", response.StatusCode)
	}
}

// The removal check of this image: it passes while SpiceDB has no AuthZEN API
// of its own. When it fails, a release has brought one, and README.md says
// how to remove the image.
func TestSpiceDBHasNoAuthZENAPIOfItsOwn(t *testing.T) {
	const remove = `Removal check: %s. This SpiceDB release may serve the AuthZEN API itself: see "Removal" in README.md.`

	status, answer := ask(t, gateway, "/access/v1/evaluation", key, question("ada", "view", "document", "plan"))
	if _, decided := answer["decision"]; status == http.StatusOK || decided {
		t.Errorf(remove, fmt.Sprintf("SpiceDB's own HTTP API answered an Access Evaluation with %d %v", status, answer))
	}

	// Where the standard has a decision point publish its endpoints.
	response, err := http.Get(gateway + "/.well-known/authzen-configuration")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK {
		t.Errorf(remove, "SpiceDB's own HTTP API publishes AuthZEN metadata")
	}

	// An API that a flag turns on would be named in the server's options.
	options, err := exec.Command(spicedbBinary(), "serve", "--help").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(options)), "authzen") {
		t.Errorf(remove, "`spicedb serve --help` names AuthZEN")
	}
}
