package main

import (
	"net/http"

	"github.com/julienschmidt/httprouter"
)

func (app *application) healthCheckHandler(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
	env := envelope{
		"status": "available",
		"system_info": map[string]string{
			"environment": app.config.env,
			"version":     version,
		},
	}
	app.writeJSON(w, http.StatusOK, env, nil)

}
