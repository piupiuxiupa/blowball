package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestModelCatalogMutationAndRefreshRoutesAbsent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	registerBoth(router, stubRouteDeps())

	for _, target := range []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: "/api/v1/models"},
		{method: http.MethodPut, path: "/api/v1/models/gpt-5"},
		{method: http.MethodPatch, path: "/api/v1/models/gpt-5"},
		{method: http.MethodDelete, path: "/api/v1/models/gpt-5"},
		{method: http.MethodPost, path: "/api/v1/models/refresh"},
		{method: http.MethodPost, path: "/api/v1/model-catalog/reload"},
	} {
		t.Run(target.method+" "+target.path, func(t *testing.T) {
			request := httptest.NewRequest(target.method, target.path, nil)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			assert.Equal(t, http.StatusNotFound, response.Code)
		})
	}
}
