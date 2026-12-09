package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clicd/internal/config"
)

func TestIPv4NATQuotaRequiresAdministrator(t *testing.T) {
	token := loginFirewallSubUser(t)
	container := config.FindContainer(11)
	container.PortMappingLimit = 2
	handler := AuthMiddleware(SubUserMiddleware(HandleSingleContainer))
	for _, prefix := range []string{"/api/containers/", "/api/v1/containers/"} {
		path := prefix + "11/ipv4-nat-quota"
		response := requestFirewallAs(handler, token, http.MethodPut, path, `{"port_mapping_limit":3}`)
		if response.Code != http.StatusForbidden {
			t.Fatalf("sub-user PUT %s = %d: %s", path, response.Code, response.Body.String())
		}
		for _, tc := range []struct {
			auth AuthContext
			code int
		}{
			{AuthContext{Type: authTypeAPIKey, Scopes: []string{"container:network"}, ContainerUUIDs: []string{"owned-uuid"}}, http.StatusForbidden},
			{AuthContext{Type: authTypeAdmin}, http.StatusOK},
		} {
			request := httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"port_mapping_limit":2}`))
			response := httptest.NewRecorder()
			HandleSingleContainer(response, withAuthContext(request, tc.auth))
			if response.Code != tc.code {
				t.Fatalf("%s PUT %s = %d, want %d: %s", tc.auth.Type, path, response.Code, tc.code, response.Body.String())
			}
		}
	}
	if container.PortMappingLimit != 2 {
		t.Fatalf("unauthorized request changed quota to %d", container.PortMappingLimit)
	}
}
