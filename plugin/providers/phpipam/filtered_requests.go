package phpipam

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/pavel-z1/phpipam-sdk-go/controllers/addresses"
	"github.com/pavel-z1/phpipam-sdk-go/controllers/sections"
	"github.com/pavel-z1/phpipam-sdk-go/controllers/subnets"
)

// phpIPAM answers a filter that matches nothing with this 404 message.
const filterNoResultsMessage = "No results (filter applied)"

// filterQuery builds the query string for an exact filter_by/filter_value
// match.
func filterQuery(filterBy, filterValue string) string {
	params := url.Values{}
	params.Set("filter_by", filterBy)
	params.Set("filter_value", filterValue)
	params.Set("filter_match", "full")
	return params.Encode()
}

// isFilterNoResults reports whether err is phpIPAM saying that the filter
// matched nothing, as opposed to the request failing.
func isFilterNoResults(err error) bool {
	return err != nil && strings.Contains(err.Error(), filterNoResultsMessage)
}

// getSubnetsInSectionFiltered GETs the subnets in a section whose filterBy
// field equals filterValue.
//
// phpIPAM compares with PHP's loose ==, so the result can hold rows that
// are not an exact match (for example "010" and "10"). Callers must check
// the rows again.
func getSubnetsInSectionFiltered(c *sections.Controller, id int, filterBy, filterValue string) (out []subnets.Subnet, err error) {
	err = c.SendRequest("GET", fmt.Sprintf("/sections/%d/subnets/?%s", id, filterQuery(filterBy, filterValue)), &struct{}{}, &out)
	if isFilterNoResults(err) {
		return []subnets.Subnet{}, nil
	}
	return
}

// getAddressesInSubnetFiltered GETs the addresses in a subnet whose filterBy
// field equals filterValue.
//
// phpIPAM compares with PHP's loose ==, so the result can hold rows that
// are not an exact match. Callers must check the rows again.
func getAddressesInSubnetFiltered(c *subnets.Controller, id int, filterBy, filterValue string) (out []addresses.Address, err error) {
	err = c.SendRequest("GET", fmt.Sprintf("/subnets/%d/addresses/?%s", id, filterQuery(filterBy, filterValue)), &struct{}{}, &out)
	if isFilterNoResults(err) {
		return []addresses.Address{}, nil
	}
	return
}
