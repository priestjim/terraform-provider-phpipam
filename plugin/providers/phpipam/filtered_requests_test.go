package phpipam

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/pavel-z1/phpipam-sdk-go/controllers/addresses"
	"github.com/pavel-z1/phpipam-sdk-go/controllers/sections"
	"github.com/pavel-z1/phpipam-sdk-go/controllers/subnets"
	"github.com/pavel-z1/phpipam-sdk-go/phpipam"
	"github.com/pavel-z1/phpipam-sdk-go/phpipam/session"
)

// fakePHPIPAM serves canned phpIPAM API responses and records the requests
// it receives. Rows are filtered the way phpIPAM 1.9 does it: filter_match
// full keeps rows whose field is loosely equal (PHP ==) to filter_value.
type fakePHPIPAM struct {
	t        *testing.T
	mu       sync.Mutex
	requests []string
	// rows by path, such as "/subnets/3/addresses/"
	rows map[string][]map[string]interface{}
	// custom fields by path, such as "/addresses/7/"
	objects map[string]map[string]interface{}
}

func (f *fakePHPIPAM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/app")
	f.mu.Lock()
	f.requests = append(f.requests, path+"?"+r.URL.RawQuery)
	f.mu.Unlock()

	reply := func(code int, data interface{}, message string) {
		w.WriteHeader(code)
		body := map[string]interface{}{"code": code, "success": code < 300}
		if data != nil {
			body["data"] = data
		}
		if message != "" {
			body["message"] = message
		}
		if err := json.NewEncoder(w).Encode(body); err != nil {
			f.t.Fatal(err)
		}
	}

	if obj, ok := f.objects[path]; ok {
		reply(200, obj, "")
		return
	}
	rows, ok := f.rows[path]
	if !ok {
		reply(404, nil, "Not found")
		return
	}
	q := r.URL.Query()
	if by := q.Get("filter_by"); by != "" {
		if q.Get("filter_match") != "full" {
			f.t.Fatalf("unexpected filter_match %q in %s", q.Get("filter_match"), r.URL)
		}
		kept := make([]map[string]interface{}, 0)
		for _, row := range rows {
			if phpLooseEqual(row[by], q.Get("filter_value")) {
				kept = append(kept, row)
			}
		}
		if len(kept) == 0 {
			reply(404, nil, "No results (filter applied)")
			return
		}
		rows = kept
	}
	reply(200, rows, "")
}

// phpLooseEqual is the part of PHP 8's == that matters here: two numeric
// strings compare as numbers ("07" == "7"), other strings compare exactly.
func phpLooseEqual(v interface{}, s string) bool {
	str, ok := v.(string)
	if !ok {
		return false
	}
	a, errA := strconv.ParseFloat(strings.TrimSpace(str), 64)
	b, errB := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if errA == nil && errB == nil {
		return a == b
	}
	return str == s
}

func (f *fakePHPIPAM) Requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func newFakeClient(t *testing.T, f *fakePHPIPAM) *ProviderPHPIPAMClient {
	t.Helper()
	f.t = t
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	// With no user name the SDK sends the password as the token and skips login.
	sess := session.NewSession(phpipam.Config{AppID: "app", Endpoint: srv.URL, Password: "token"})
	return &ProviderPHPIPAMClient{
		addressesController: addresses.NewController(sess),
		sectionsController:  sections.NewController(sess),
		subnetsController:   subnets.NewController(sess),
	}
}

func addressIDs(v []addresses.Address) []int {
	ids := make([]int, 0, len(v))
	for _, a := range v {
		ids = append(ids, a.ID)
	}
	sort.Ints(ids)
	return ids
}

func subnetIDs(v []subnets.Subnet) []int {
	ids := make([]int, 0, len(v))
	for _, s := range v {
		ids = append(ids, s.ID)
	}
	sort.Ints(ids)
	return ids
}

func subnetAddressRows() map[string][]map[string]interface{} {
	return map[string][]map[string]interface{}{
		"/subnets/3/addresses/": {
			{"id": "1", "subnetId": "3", "ip": "10.0.0.1", "description": "web", "hostname": "a.example"},
			{"id": "2", "subnetId": "3", "ip": "10.0.0.2", "description": "db", "hostname": "web"},
			{"id": "3", "subnetId": "3", "ip": "10.0.0.3", "description": "10", "hostname": "c.example"},
			{"id": "4", "subnetId": "3", "ip": "10.0.0.4", "description": "010", "hostname": "d.example"},
		},
		"/subnets/4/addresses/": {},
	}
}

func TestAddressSearchInSubnet(t *testing.T) {
	cases := []struct {
		name     string
		args     map[string]interface{}
		want     []int
		wantErr  string
		requests []string
	}{
		{
			name:     "description is filtered by phpIPAM",
			args:     map[string]interface{}{"description": "web"},
			want:     []int{1},
			requests: []string{"/subnets/3/addresses/?filter_by=description&filter_match=full&filter_value=web"},
		},
		{
			name:     "hostname is filtered by phpIPAM",
			args:     map[string]interface{}{"hostname": "web"},
			want:     []int{2},
			requests: []string{"/subnets/3/addresses/?filter_by=hostname&filter_match=full&filter_value=web"},
		},
		{
			name:     "loose PHP match is checked again",
			args:     map[string]interface{}{"description": "10"},
			want:     []int{3},
			requests: []string{"/subnets/3/addresses/?filter_by=description&filter_match=full&filter_value=10"},
		},
		{
			name:     "description and hostname select either match",
			args:     map[string]interface{}{"description": "web", "hostname": "web"},
			want:     []int{1, 2},
			requests: []string{"/subnets/3/addresses/?"},
		},
		{
			name:     "no match is an empty result",
			args:     map[string]interface{}{"description": "nothing"},
			want:     []int{},
			requests: []string{"/subnets/3/addresses/?filter_by=description&filter_match=full&filter_value=nothing"},
		},
		{
			name:     "empty subnet is an error",
			args:     map[string]interface{}{"subnet_id": 4, "custom_field_filter": map[string]interface{}{"custom_rack": "x"}},
			wantErr:  "No addresses were found in the supplied subnet",
			requests: []string{"/subnets/4/addresses/?"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakePHPIPAM{rows: subnetAddressRows()}
			client := newFakeClient(t, f)
			if _, ok := tc.args["subnet_id"]; !ok {
				tc.args["subnet_id"] = 3
			}
			d := schema.TestResourceDataRaw(t, dataSourcePHPIPAMAddresses().Schema, tc.args)

			got, err := addressSearchInSubnet(d, client)
			switch {
			case tc.wantErr != "":
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
			case err != nil:
				t.Fatal(err)
			case !reflect.DeepEqual(addressIDs(got), tc.want):
				t.Fatalf("ids = %v, want %v", addressIDs(got), tc.want)
			}
			if !reflect.DeepEqual(f.Requests(), tc.requests) {
				t.Fatalf("requests = %q, want %q", f.Requests(), tc.requests)
			}
		})
	}
}

func TestAddressSearchInSubnetCustomFields(t *testing.T) {
	cases := []struct {
		name   string
		filter map[string]interface{}
		want   []int
	}{
		// Go's regexp, not PCRE, decides. PCRE's $ matches before a final
		// newline and .* matches a NULL field, Go's do not.
		{name: "anchored pattern", filter: map[string]interface{}{"custom_rack": "^r1$"}, want: []int{1}},
		{name: "null field never matches", filter: map[string]interface{}{"custom_rack": ".*"}, want: []int{1, 2}},
		{name: "slash in pattern", filter: map[string]interface{}{"custom_path": "^a/b$"}, want: []int{2}},
		{name: "all keys must match", filter: map[string]interface{}{"custom_rack": "^r", "custom_path": "^a/b$"}, want: []int{2}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakePHPIPAM{rows: map[string][]map[string]interface{}{
				"/subnets/3/addresses/": {
					{"id": "1", "subnetId": "3", "ip": "10.0.0.1", "custom_fields": map[string]interface{}{"custom_rack": "r1", "custom_path": "x"}},
					{"id": "2", "subnetId": "3", "ip": "10.0.0.2", "custom_fields": map[string]interface{}{"custom_rack": "r1\n", "custom_path": "a/b"}},
					{"id": "3", "subnetId": "3", "ip": "10.0.0.3", "custom_fields": map[string]interface{}{"custom_rack": nil, "custom_path": nil}},
				},
			}}
			client := newFakeClient(t, f)
			d := schema.TestResourceDataRaw(t, dataSourcePHPIPAMAddresses().Schema, map[string]interface{}{
				"subnet_id":           3,
				"custom_field_filter": tc.filter,
			})

			got, err := addressSearchInSubnet(d, client)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(addressIDs(got), tc.want) {
				t.Fatalf("ids = %v, want %v", addressIDs(got), tc.want)
			}
			// One unfiltered request: regex filters are not sent to phpIPAM,
			// and nested custom fields avoid a request per address.
			if want := []string{"/subnets/3/addresses/?"}; !reflect.DeepEqual(f.Requests(), want) {
				t.Fatalf("requests = %q, want %q", f.Requests(), want)
			}
		})
	}
}

func TestAddressSearchInSubnetFetchesCustomFieldsWhenNotNested(t *testing.T) {
	f := &fakePHPIPAM{
		rows: map[string][]map[string]interface{}{
			"/subnets/3/addresses/": {
				{"id": "1", "subnetId": "3", "ip": "10.0.0.1"},
				{"id": "2", "subnetId": "3", "ip": "10.0.0.2"},
			},
		},
		objects: map[string]map[string]interface{}{
			"/addresses/1/":             {"id": "1", "custom_rack": "r1"},
			"/addresses/2/":             {"id": "2", "custom_rack": "r2"},
			"/addresses/custom_fields/": {"custom_rack": map[string]interface{}{"name": "custom_rack"}},
		},
	}
	client := newFakeClient(t, f)
	d := schema.TestResourceDataRaw(t, dataSourcePHPIPAMAddresses().Schema, map[string]interface{}{
		"subnet_id":           3,
		"custom_field_filter": map[string]interface{}{"custom_rack": "^r2$"},
	})

	got, err := addressSearchInSubnet(d, client)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{2}; !reflect.DeepEqual(addressIDs(got), want) {
		t.Fatalf("ids = %v, want %v", addressIDs(got), want)
	}
}

func TestSubnetSearchInSection(t *testing.T) {
	rows := func() map[string][]map[string]interface{} {
		return map[string][]map[string]interface{}{
			"/sections/1/subnets/": {
				{"id": "10", "sectionId": "1", "subnet": "10.1.0.0", "mask": "24", "description": "Customer 1", "custom_fields": map[string]interface{}{"custom_site": "ams"}},
				{"id": "11", "sectionId": "1", "subnet": "10.2.0.0", "mask": "24", "description": "customer 2", "custom_fields": map[string]interface{}{"custom_site": "ams\n"}},
				{"id": "12", "sectionId": "1", "subnet": "10.3.0.0", "mask": "24", "description": "7", "custom_fields": map[string]interface{}{"custom_site": nil}},
				{"id": "13", "sectionId": "1", "subnet": "10.4.0.0", "mask": "24", "description": "07", "custom_fields": map[string]interface{}{"custom_site": "fra"}},
				{"id": "14", "sectionId": "1", "subnet": "", "mask": "", "description": "Customer folder", "isFolder": "1", "custom_fields": map[string]interface{}{"custom_site": "ams"}},
			},
		}
	}
	cases := []struct {
		name     string
		args     map[string]interface{}
		want     []int
		wantErr  string
		requests []string
	}{
		{
			name:     "description is filtered by phpIPAM",
			args:     map[string]interface{}{"description": "Customer 1"},
			want:     []int{10},
			requests: []string{"/sections/1/subnets/?filter_by=description&filter_match=full&filter_value=Customer+1"},
		},
		{
			name:     "loose PHP match is checked again",
			args:     map[string]interface{}{"description": "7"},
			want:     []int{12},
			requests: []string{"/sections/1/subnets/?filter_by=description&filter_match=full&filter_value=7"},
		},
		{
			name:     "no match is an empty result",
			args:     map[string]interface{}{"description": "nothing"},
			want:     []int{},
			requests: []string{"/sections/1/subnets/?filter_by=description&filter_match=full&filter_value=nothing"},
		},
		{
			name:     "description_match uses Go regexp",
			args:     map[string]interface{}{"description_match": "^Customer"},
			want:     []int{10, 14},
			requests: []string{"/sections/1/subnets/?"},
		},
		{
			name:     "custom_field_filter uses Go regexp and skips folders",
			args:     map[string]interface{}{"custom_field_filter": map[string]interface{}{"custom_site": "^ams$"}},
			want:     []int{10},
			requests: []string{"/sections/1/subnets/?"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakePHPIPAM{rows: rows()}
			client := newFakeClient(t, f)
			tc.args["section_id"] = 1
			d := schema.TestResourceDataRaw(t, dataSourcePHPIPAMSubnets().Schema, tc.args)

			got, err := subnetSearchInSection(d, client)
			switch {
			case tc.wantErr != "":
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
			case err != nil:
				t.Fatal(err)
			case !reflect.DeepEqual(subnetIDs(got), tc.want):
				t.Fatalf("ids = %v, want %v", subnetIDs(got), tc.want)
			}
			if !reflect.DeepEqual(f.Requests(), tc.requests) {
				t.Fatalf("requests = %q, want %q", f.Requests(), tc.requests)
			}
		})
	}
}

func TestFilterQueryEncoding(t *testing.T) {
	q, err := url.ParseQuery(filterQuery("description", "a&b=c /d%"))
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("filter_value") != "a&b=c /d%" || q.Get("filter_by") != "description" || q.Get("filter_match") != "full" {
		t.Fatalf("query = %v", q)
	}
}
