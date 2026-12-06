package main

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"
	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
	"github.com/shopspring/decimal"
)

// loadProject reads :id and returns that project if the current user owns
// it. On failure it has already written the response and returns false.
// Another user's project is reported as not found, so ids are not leaked.
func (app *application) loadProject(w http.ResponseWriter, r *http.Request) (*data.Project, bool) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return nil, false
	}
	user := app.contextGetUser(r)
	project, err := app.models.Projects.Get(r.Context(), id, user.ID)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return nil, false
	}
	return project, true
}

// checkTariffScheme adds a validation error if the project points at a
// tariff scheme that does not exist. It returns false on a server error.
func (app *application) checkTariffScheme(w http.ResponseWriter, r *http.Request, v *validator.Validator, p *data.Project) bool {
	if p.TariffSchemeID == nil || *p.TariffSchemeID < 1 {
		return true
	}
	exists, err := app.models.TariffSchemes.Exists(r.Context(), *p.TariffSchemeID)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return false
	}
	v.Check(exists, "tariff_scheme_id", "does not exist")
	return true
}

func (app *application) createProjectHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Title               string           `json:"title"`
		SiteType            string           `json:"site_type"`
		MonthlyBill         *decimal.Decimal `json:"monthly_bill"`
		TariffSchemeID      *int64           `json:"tariff_scheme_id"`
		FlatElectricityRate *decimal.Decimal `json:"flat_electricity_rate"`
		Latitude            *float64         `json:"latitude"`
		Longitude           *float64         `json:"longitude"`
		DailyLoadKWh        *decimal.Decimal `json:"daily_load_kwh"`
		SystemKWp           *decimal.Decimal `json:"system_kwp"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	// The owner is always the caller, never a value from the request body.
	user := app.contextGetUser(r)
	project := &data.Project{
		UserID:              user.ID,
		Title:               input.Title,
		SiteType:            input.SiteType,
		TariffSchemeID:      input.TariffSchemeID,
		FlatElectricityRate: input.FlatElectricityRate,
		Latitude:            input.Latitude,
		Longitude:           input.Longitude,
		DailyLoadKWh:        input.DailyLoadKWh,
		SystemKWp:           input.SystemKWp,
	}
	if project.SiteType == "" {
		project.SiteType = "residential"
	}

	v := validator.New()
	v.Check(input.MonthlyBill != nil, "monthly_bill", "must be provided")
	if input.MonthlyBill != nil {
		project.MonthlyBill = *input.MonthlyBill
	}
	data.ValidateProject(v, project)
	if !app.checkTariffScheme(w, r, v, project) {
		return
	}
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	err := app.models.Projects.Insert(r.Context(), project)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrUnknownTariffScheme):
			v.AddError("tariff_scheme_id", "does not exist")
			app.failedValidationResponse(w, r, v.Errors)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	headers := make(http.Header)
	headers.Set("Location", fmt.Sprintf("/v1/projects/%d", project.ID))
	err = app.writeJSON(w, http.StatusCreated, envelope{"data": project}, headers)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) showProjectHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}
	err := app.writeJSON(w, http.StatusOK, envelope{"data": project}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) listProjectsHandler(w http.ResponseWriter, r *http.Request) {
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
		"id", "title", "created_at", "updated_at", "-id", "-title", "-created_at", "-updated_at"}

	if data.ValidateFilters(v, input.Filters); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	user := app.contextGetUser(r)
	projects, metadata, err := app.models.Projects.GetAllForUser(r.Context(), user.ID, input.Title, input.Filters)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"data": projects, "metadata": metadata}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) updateProjectHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}

	// Nullable fields use optional so that null clears them and an absent
	// key leaves them as they are.
	var input struct {
		Title               *string                   `json:"title"`
		SiteType            *string                   `json:"site_type"`
		MonthlyBill         *decimal.Decimal          `json:"monthly_bill"`
		TariffSchemeID      optional[int64]           `json:"tariff_scheme_id"`
		FlatElectricityRate optional[decimal.Decimal] `json:"flat_electricity_rate"`
		Latitude            optional[float64]         `json:"latitude"`
		Longitude           optional[float64]         `json:"longitude"`
		DailyLoadKWh        optional[decimal.Decimal] `json:"daily_load_kwh"`
		SystemKWp           optional[decimal.Decimal] `json:"system_kwp"`
		// Optional optimistic-locking check: the version the client edited.
		Version *int `json:"version"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}
	if input.Version != nil && *input.Version != project.Version {
		app.errEditConflictResponse(w, r)
		return
	}

	if input.Title != nil {
		project.Title = *input.Title
	}
	if input.SiteType != nil {
		project.SiteType = *input.SiteType
	}
	if input.MonthlyBill != nil {
		project.MonthlyBill = *input.MonthlyBill
	}
	if input.TariffSchemeID.Set {
		project.TariffSchemeID = input.TariffSchemeID.Value
	}
	if input.FlatElectricityRate.Set {
		project.FlatElectricityRate = input.FlatElectricityRate.Value
	}
	if input.Latitude.Set {
		project.Latitude = input.Latitude.Value
	}
	if input.Longitude.Set {
		project.Longitude = input.Longitude.Value
	}
	if input.DailyLoadKWh.Set {
		project.DailyLoadKWh = input.DailyLoadKWh.Value
	}
	if input.SystemKWp.Set {
		project.SystemKWp = input.SystemKWp.Value
	}

	v := validator.New()
	data.ValidateProject(v, project)
	if !app.checkTariffScheme(w, r, v, project) {
		return
	}
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	err := app.models.Projects.Update(r.Context(), project)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrEditConflict):
			app.errEditConflictResponse(w, r)
		case errors.Is(err, data.ErrUnknownTariffScheme):
			v.AddError("tariff_scheme_id", "does not exist")
			app.failedValidationResponse(w, r, v.Errors)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	err = app.writeJSON(w, http.StatusOK, envelope{"data": project}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) deleteProjectHandler(w http.ResponseWriter, r *http.Request) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return
	}
	user := app.contextGetUser(r)
	err = app.models.Projects.Delete(r.Context(), id, user.ID)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"message": "project deleted successfully"}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}
