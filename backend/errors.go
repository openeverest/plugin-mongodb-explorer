package main

import (
	"errors"
	"net/http"

	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/x/mongo/driver/topology"
)

// requestError is a request rejected before calling OpenEverest or MongoDB.
type requestError struct {
	status  int
	message string
}

func (e *requestError) Error() string { return e.message }

// everestError is a failed OpenEverest API call.
type everestError struct {
	status  int
	message string
}

func (e *everestError) Error() string { return e.message }

// connectError marks failures to reach MongoDB, as opposed to failed commands.
type connectError struct{ err error }

func (e *connectError) Error() string { return "connect to MongoDB: " + e.err.Error() }
func (e *connectError) Unwrap() error { return e.err }

const (
	mongoErrUnauthorized      = 13
	mongoErrMaxTimeMSExpired  = 50
	mongoErrExceededTimeLimit = 262
)

// errorStatus tells the user's mistakes from failures behind the plugin.
func errorStatus(err error) int {
	var request *requestError
	var everest *everestError
	var connect *connectError
	var selection topology.ServerSelectionError
	var command mongo.CommandError
	switch {
	case errors.As(err, &request):
		return request.status
	case errors.As(err, &everest):
		switch everest.status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			return everest.status
		}
		return http.StatusBadGateway
	case errors.As(err, &connect), errors.As(err, &selection):
		return http.StatusBadGateway
	case mongo.IsTimeout(err):
		return http.StatusGatewayTimeout
	case mongo.IsNetworkError(err):
		return http.StatusBadGateway
	case errors.As(err, &command):
		switch command.Code {
		case mongoErrUnauthorized:
			return http.StatusForbidden
		case mongoErrMaxTimeMSExpired, mongoErrExceededTimeLimit:
			return http.StatusGatewayTimeout
		}
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func writeError(w http.ResponseWriter, err error) {
	apiError(w, errorStatus(err), err.Error())
}
