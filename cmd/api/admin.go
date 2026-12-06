package main

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"
	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
)

// The admin API backs the admin dashboard. Every route needs the
// admin:access permission; tariff editing stays on /v1/tariff-schemes and
// needs tariffs:write as before.

const adminPermission = "admin:access"

// adminPermissionSet is what "make admin" in the dashboard grants.
var adminPermissionSet = []string{adminPermission, "tariffs:write", "edocs:read", "edocs:write", "metrics:read"}

func (app *application) adminStatsHandler(w http.ResponseWriter, r *http.Request) {
	stats, err := app.models.Admin.Stats(r.Context())
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	if err := app.writeJSON(w, http.StatusOK, envelope{"data": stats}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) adminListUsersHandler(w http.ResponseWriter, r *http.Request) {
	qs := r.URL.Query()
	v := validator.New()
	filters := data.Filters{
		Page:         app.readInt(qs, "page", 1, v),
		PageSize:     app.readInt(qs, "page_size", 20, v),
		Sort:         app.readString(qs, "sort", "-created_at"),
		SortSafeList: []string{"id", "name", "email", "created_at", "-id", "-name", "-email", "-created_at"},
	}
	if data.ValidateFilters(v, filters); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}
	users, meta, err := app.models.Admin.ListUsers(r.Context(), strings.TrimSpace(qs.Get("search")), filters)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	if err := app.writeJSON(w, http.StatusOK, envelope{"data": users, "metadata": meta}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) adminUserOr404(w http.ResponseWriter, r *http.Request) (*data.AdminUser, bool) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return nil, false
	}
	u, err := app.models.Admin.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, data.ErrRecordNotFound) {
			app.notFoundResponse(w, r)
		} else {
			app.serverErrorResponse(w, r, err)
		}
		return nil, false
	}
	return u, true
}

func (app *application) adminShowUserHandler(w http.ResponseWriter, r *http.Request) {
	u, ok := app.adminUserOr404(w, r)
	if !ok {
		return
	}
	if err := app.writeJSON(w, http.StatusOK, envelope{"data": u}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// adminUpdateUserHandler renames a user or changes whether they're activated.
func (app *application) adminUpdateUserHandler(w http.ResponseWriter, r *http.Request) {
	u, ok := app.adminUserOr404(w, r)
	if !ok {
		return
	}
	var input struct {
		Name      *string `json:"name"`
		Activated *bool   `json:"activated"`
		Version   *int    `json:"version"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}
	if input.Version != nil && *input.Version != u.Version {
		app.errEditConflictResponse(w, r)
		return
	}
	if input.Name != nil {
		u.Name = strings.TrimSpace(*input.Name)
	}
	if input.Activated != nil {
		u.Activated = *input.Activated
	}

	v := validator.New()
	v.Check(u.Name != "", "name", "must be provided")
	v.Check(utf8.RuneCountInString(u.Name) <= 500, "name", "must not be more than 500 characters long")
	v.Check(u.ID != app.contextGetUser(r).ID || u.Activated, "activated", "you can't deactivate your own account")
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}
	if err := app.models.Admin.UpdateUser(r.Context(), u); err != nil {
		if errors.Is(err, data.ErrEditConflict) {
			app.errEditConflictResponse(w, r)
		} else {
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	if err := app.writeJSON(w, http.StatusOK, envelope{"data": u}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) adminDeleteUserHandler(w http.ResponseWriter, r *http.Request) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return
	}
	if id == app.contextGetUser(r).ID {
		app.conflictResponse(w, r, "self_delete", "you can't delete your own account here")
		return
	}
	if err := app.models.Admin.DeleteUser(r.Context(), id); err != nil {
		if errors.Is(err, data.ErrRecordNotFound) {
			app.notFoundResponse(w, r)
		} else {
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	if err := app.writeJSON(w, http.StatusOK, envelope{"message": "user deleted successfully"}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) adminSetPermissionsHandler(w http.ResponseWriter, r *http.Request) {
	u, ok := app.adminUserOr404(w, r)
	if !ok {
		return
	}
	var input struct {
		Permissions []string `json:"permissions"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}
	v := validator.New()
	v.Check(input.Permissions != nil, "permissions", "must be provided")
	v.Check(len(input.Permissions) <= 50, "permissions", "must not contain more than 50 codes")
	if u.ID == app.contextGetUser(r).ID {
		v.Check(slices.Contains(input.Permissions, adminPermission), "permissions", "you can't remove admin:access from yourself")
	}
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}
	if err := app.models.Admin.SetPermissions(r.Context(), u.ID, input.Permissions); err != nil {
		if errors.Is(err, data.ErrUnknownPermission) {
			app.failedValidationResponse(w, r, map[string]string{"permissions": "contains an unknown permission code"})
		} else {
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	u, err := app.models.Admin.GetUser(r.Context(), u.ID)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	if err := app.writeJSON(w, http.StatusOK, envelope{"data": u}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) adminListPermissionsHandler(w http.ResponseWriter, r *http.Request) {
	codes, err := app.models.Admin.AllPermissions(r.Context())
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	if err := app.writeJSON(w, http.StatusOK, envelope{"data": codes, "admin_set": adminPermissionSet}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) adminListProjectsHandler(w http.ResponseWriter, r *http.Request) {
	qs := r.URL.Query()
	v := validator.New()
	filters := data.Filters{
		Page:         app.readInt(qs, "page", 1, v),
		PageSize:     app.readInt(qs, "page_size", 20, v),
		Sort:         app.readString(qs, "sort", "-created_at"),
		SortSafeList: []string{"id", "title", "created_at", "-id", "-title", "-created_at"},
	}
	ownerID := app.readInt(qs, "owner_id", 0, v)
	if data.ValidateFilters(v, filters); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}
	projects, meta, err := app.models.Admin.ListProjects(r.Context(), strings.TrimSpace(qs.Get("search")), int64(ownerID), filters)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	if err := app.writeJSON(w, http.StatusOK, envelope{"data": projects, "metadata": meta}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) adminDeleteProjectHandler(w http.ResponseWriter, r *http.Request) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return
	}
	if err := app.models.Admin.DeleteProject(r.Context(), id); err != nil {
		if errors.Is(err, data.ErrRecordNotFound) {
			app.notFoundResponse(w, r)
		} else {
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	if err := app.writeJSON(w, http.StatusOK, envelope{"message": "project deleted successfully"}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// adminSeedTariffsHandler adds Egypt's official tariff schemes. A scheme
// whose title already exists is left alone, unless "replace" is true, in
// which case its groups, effective date and source are overwritten.
func (app *application) adminSeedTariffsHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Replace bool `json:"replace"`
	}
	if r.ContentLength != 0 {
		if err := app.readJSON(w, r, &input); err != nil {
			app.badRequestResponse(w, r, err)
			return
		}
	}

	result := map[string][]string{"created": {}, "updated": {}, "skipped": {}}
	for _, official := range data.OfficialTariffs() {
		existing, err := app.models.TariffSchemes.GetByTitle(r.Context(), official.Title)
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			s := official
			if err := app.models.TariffSchemes.Insert(r.Context(), &s); err != nil {
				app.serverErrorResponse(w, r, err)
				return
			}
			result["created"] = append(result["created"], official.Title)
		case err != nil:
			app.serverErrorResponse(w, r, err)
			return
		case input.Replace:
			existing.EffectiveFrom = official.EffectiveFrom
			existing.Source = official.Source
			existing.Currency = official.Currency
			existing.StampPerKWh = official.StampPerKWh
			existing.ZeroMonthFee = official.ZeroMonthFee
			if err := app.models.TariffSchemes.Update(r.Context(), existing); err != nil {
				app.serverErrorResponse(w, r, err)
				return
			}
			if err := app.models.TariffSchemes.ReplaceGroups(r.Context(), existing.ID, official.Groups); err != nil {
				app.serverErrorResponse(w, r, err)
				return
			}
			result["updated"] = append(result["updated"], official.Title)
		default:
			result["skipped"] = append(result["skipped"], official.Title)
		}
	}
	if err := app.writeJSON(w, http.StatusOK, envelope{"data": result}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}
