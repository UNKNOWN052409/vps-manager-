package waf

import (
	"testing"
)

func TestNewEngineDefaultRules(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	rules := e.Rules()
	if len(rules) == 0 {
		t.Fatal("expected default rules, got none")
	}
	// Verify all major categories present
	cats := map[Category]bool{}
	for _, r := range rules {
		cats[r.Category] = true
	}
	for _, c := range []Category{CatSQLInjection, CatXSS, CatPathTraversal, CatCommandInjection, CatLFI, CatSSRF, CatOpenRedirect, CatRCE} {
		if !cats[c] {
			t.Errorf("missing category: %s", c)
		}
	}
}

func TestSQLInjectionTautology(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		input   string
		blocked bool
	}{
		{"username=admin&password= OR 1=1--", true},
		{"username=admin&password=admin", false},
		{"search=test UNION SELECT * FROM users", true},
		{"search=test", false},
		{"id=1; DROP TABLE users", true},
		{"id=1", false},
	}
	for _, tc := range tests {
		results := e.InspectQuery(tc.input)
		blocked := e.IsBlocked(results)
		if blocked != tc.blocked {
			t.Errorf("InspectQuery(%q): blocked=%v, want %v. Matches: %v", tc.input, blocked, tc.blocked, results)
		}
	}
}

func TestXSSDetection(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		input   string
		blocked bool
		cat     Category
	}{
		{"<script>alert(1)</script>", true, CatXSS},
		{"<img src=x onerror=alert(1)>", true, CatXSS},
		{"javascript:alert(1)", true, CatXSS},
		{"hello world", false, ""},
		{"<b>bold text</b>", false, ""},
	}
	for _, tc := range tests {
		results := e.InspectURI(tc.input)
		blocked := e.IsBlocked(results)
		if blocked != tc.blocked {
			t.Errorf("InspectURI(%q): blocked=%v, want %v. Matches: %v", tc.input, blocked, tc.blocked, results)
		}
		if blocked && tc.cat != "" && len(results) > 0 {
			if results[0].Category != tc.cat {
				t.Errorf("expected category %s, got %s", tc.cat, results[0].Category)
			}
		}
	}
}

func TestPathTraversal(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		input   string
		blocked bool
	}{
		{"/../../../etc/passwd", true},
		{"/%2e%2e/%2e%2e/etc/passwd", true},
		{"/assets/css/style.css", false},
		{"/api/v1/users/123", false},
	}
	for _, tc := range tests {
		results := e.InspectURI(tc.input)
		blocked := e.IsBlocked(results)
		if blocked != tc.blocked {
			t.Errorf("InspectURI(%q): blocked=%v, want %v", tc.input, blocked, tc.blocked)
		}
	}
}

func TestCommandInjection(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		input   string
		blocked bool
	}{
		{"host=localhost | whoami", true},
		{"host=localhost; rm -rf /", true},
		{"host=localhost", false},
		{"$(cat /etc/passwd)", true},
	}
	for _, tc := range tests {
		results := e.InspectQuery(tc.input)
		blocked := e.IsBlocked(results)
		if blocked != tc.blocked {
			t.Errorf("InspectQuery(%q): blocked=%v, want %v. Results: %v", tc.input, blocked, tc.blocked, results)
		}
	}
}

func TestSSRFDetection(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		input   string
		blocked bool
	}{
		{"url=http://169.254.169.254/latest/meta-data/", true},
		{"url=http://192.168.1.1/admin", true},
		{"url=http://10.0.0.1/internal", true},
		{"url=https://api.example.com/v1", false},
		{"url=http://localhost:8080/admin", true},
	}
	for _, tc := range tests {
		results := e.InspectQuery(tc.input)
		blocked := e.IsBlocked(results)
		if blocked != tc.blocked {
			t.Errorf("InspectQuery(%q): blocked=%v, want %v", tc.input, blocked, tc.blocked)
		}
	}
}

func TestNormalRequestsPass(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}

	normalRequests := []struct {
		uri   string
		query string
		body  string
	}{
		{"/api/v1/users", "page=1&limit=20", ""},
		{"/login", "username=john&password=secret123", ""},
		{"/search", "q=golang+web+framework", ""},
		{"/assets/main.css", "", ""},
		{"/health", "", ""},
		{"/api/v1/orders", "status=active&sort=desc", ""},
	}

	for _, nr := range normalRequests {
		results := e.InspectAll(nr.uri, nr.query, nr.body)
		if e.IsBlocked(results) {
			t.Errorf("normal request blocked: uri=%q, query=%q, results=%v", nr.uri, nr.query, results)
		}
	}
}

func TestRuleUpdate(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}

	// Initially blocks SQL injection
	results := e.InspectQuery("OR 1=1")
	if !e.IsBlocked(results) {
		t.Error("expected SQL tautology to be blocked initially")
	}

	// Update to empty rule set (no rules)
	err = e.UpdateRules([]Rule{})
	if err != nil {
		t.Fatal(err)
	}

	results = e.InspectQuery("OR 1=1")
	if e.IsBlocked(results) {
		t.Error("after clearing rules, injection should not be blocked")
	}
}

func TestHasCritical(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}

	results := e.InspectQuery("UNION SELECT * FROM users")
	if !e.HasCritical(results) {
		t.Error("UNION SELECT should be critical severity")
	}

	results = e.InspectURI("/assets/style.css")
	if e.HasCritical(results) {
		t.Error("normal CSS should not be critical")
	}
}

func TestInspectAll(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}

	// Attack in URI
	results := e.InspectAll("/../../../etc/passwd", "", "")
	if !e.IsBlocked(results) {
		t.Error("path traversal in URI should be blocked")
	}

	// Attack in query
	results = e.InspectAll("/search", "q=UNION SELECT * FROM users", "")
	if !e.IsBlocked(results) {
		t.Error("SQL injection in query should be blocked")
	}

	// Attack in body
	results = e.InspectAll("/submit", "", "<script>alert(1)</script>")
	if !e.IsBlocked(results) {
		t.Error("XSS in body should be blocked")
	}
}

func TestConcurrentWAF(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}

	// Run 50 concurrent inspections
	done := make(chan bool, 50)
	for i := 0; i < 50; i++ {
		go func(n int) {
			input := "OR 1=1--"
			if n%2 == 0 {
				input = "<script>alert(1)</script>"
			}
			results := e.InspectAll(input, input, input)
			if len(results) == 0 {
				t.Errorf("concurrent %d: expected matches, got none", n)
			}
			done <- true
		}(i)
	}
	for i := 0; i < 50; i++ {
		<-done
	}
}

func TestBodyInspection(t *testing.T) {
	e, err := NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		body    string
		blocked bool
	}{
		{"<script>document.cookie</script>", true},
		{"{\"name\":\"john\",\"email\":\"john@example.com\"}", false},
	}
	for _, tc := range tests {
		results := e.InspectBody(tc.body)
		blocked := e.IsBlocked(results)
		if blocked != tc.blocked {
			t.Errorf("InspectBody(%q): blocked=%v, want %v. Results: %v", tc.body, blocked, tc.blocked, results)
		}
	}
}
