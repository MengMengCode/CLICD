package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"clicd/internal/config"
)

func updateIPv4NATQuota(w http.ResponseWriter, r *http.Request, id int, name string) {
	if !isAdministratorRequest(r) {
		jsonResponse(w, http.StatusForbidden, APIResponse{Success: false, Message: "Administrator permission required"})
		return
	}
	var request struct {
		Limit int `json:"port_mapping_limit"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		jsonResponse(w, http.StatusBadRequest, APIResponse{Success: false, Message: "Invalid request body"})
		return
	}
	if err := lxcManager.SetIPv4NATPortQuota(id, request.Limit); err != nil {
		if errors.Is(err, config.ErrInvalidIPv4NATQuota) {
			jsonResponse(w, http.StatusBadRequest, APIResponse{Success: false, Message: err.Error()})
			return
		}
		jsonResponse(w, http.StatusInternalServerError, APIResponse{Success: false, Message: "Failed to save IPv4 NAT port quota"})
		return
	}
	auditRequest(r, "container.ipv4_nat_quota", name, "limit="+strconv.Itoa(request.Limit), true, "")
	jsonResponse(w, http.StatusOK, APIResponse{Success: true, Data: request})
}
