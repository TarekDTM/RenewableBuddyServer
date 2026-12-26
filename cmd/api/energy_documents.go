package main

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"
	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
)

func (app *application) createEnergyDocumentHandler(w http.ResponseWriter, r *http.Request) {

	var input struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		StorageURL  string `json:"storage_url"`
	}
	err := app.readJSON(w, r, &input)
	if err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	eDoc := &data.EnergyDocuments{
		Title:       input.Name,
		Description: input.Description,
		StorageURL:  input.StorageURL,
	}

	v := validator.New()

	if data.ValidateEDoc(v, eDoc); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}
	err = app.models.Edocs.Insert(r.Context(), eDoc)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	app.writeCreated(w, fmt.Sprintf("/v1/energy-documents/%d", eDoc.ID), envelope{"data": eDoc})
}
func (app *application) showEnergyDocumentHandler(w http.ResponseWriter, r *http.Request) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return
	}
	edoc, err := app.models.Edocs.Get(r.Context(), id)

	if err != nil {
		app.lookupFailedResponse(w, r, err)
		return
	}

	app.writeJSON(w, http.StatusOK, envelope{"data": edoc}, nil)
}

func (app *application) listEnergyDocumentsHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Title string
		data.Filters
	}
	v := validator.New()

	qs := r.URL.Query()
	input.Title = app.readString(qs, "title", "")
	input.Filters.Page = app.readInt(qs, "page", 1, v)
	input.Filters.PageSize = app.readInt(qs, "page_size", 20, v)
	input.Filters.Sort = app.readString(qs, "sort", "id")
	input.Filters.SortSafeList = []string{
		"id", "title", "created_at", "-id", "-title", "-created_at"}

	if data.ValidateFilters(v, input.Filters); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}
	edocs, metaData, err := app.models.Edocs.GetAll(r.Context(), input.Title, input.Filters)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	app.writeJSON(w, http.StatusOK, envelope{"data": edocs, "metadata": metaData}, nil)
}

func (app *application) updateEnergyDocumentHandler(w http.ResponseWriter, r *http.Request) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return
	}
	edoc, err := app.models.Edocs.Get(r.Context(), id)

	if err != nil {
		app.lookupFailedResponse(w, r, err)
		return
	}

	var input struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
		StorageURL  *string `json:"storage_url"`
	}
	err = app.readJSON(w, r, &input)
	if err != nil {
		app.badRequestResponse(w, r, err)
		return
	}
	if input.Name != nil {

		edoc.Title = *input.Name
	}
	if input.Description != nil {

		edoc.Description = *input.Description
	}
	if input.StorageURL != nil {

		edoc.StorageURL = *input.StorageURL
	}

	v := validator.New()

	if data.ValidateEDoc(v, edoc); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}
	err = app.models.Edocs.Update(r.Context(), edoc)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrEditConflict):
			app.errEditConflictResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	app.writeJSON(w, http.StatusOK, envelope{"data": edoc}, nil)
}

func (app *application) deleteEnergyDocumentHandler(w http.ResponseWriter, r *http.Request) {
	id, err := app.readIDParam(r)

	if err != nil {
		app.notFoundResponse(w, r)
		return
	}
	err = app.models.Edocs.Delete(r.Context(), id)

	if err != nil {
		app.lookupFailedResponse(w, r, err)
		return
	}
	app.writeJSON(w, http.StatusOK, envelope{"message": "energy document deleted successfully"}, nil)

}
