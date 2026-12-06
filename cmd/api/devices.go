package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"
	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
)

func (app *application) listDevicesHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}
	devices, err := app.models.Devices.GetAllForProject(r.Context(), project.ID)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"data": devices}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// createDeviceHandler registers a device and returns its API key. The key
// is only ever shown in this response.
func (app *application) createDeviceHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}

	var input struct {
		DeviceUID string  `json:"device_uid"`
		Name      *string `json:"name"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	device := &data.Device{
		ProjectID: project.ID,
		DeviceUID: strings.TrimSpace(input.DeviceUID),
		Name:      input.Name,
	}
	v := validator.New()
	if data.ValidateDevice(v, device); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	key, keyHash, err := data.NewDeviceKey()
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	err = app.models.Devices.Insert(r.Context(), device, keyHash)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrDuplicateDeviceUID):
			v.AddError("device_uid", "a device with this uid is already registered")
			app.failedValidationResponse(w, r, v.Errors)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	headers := make(http.Header)
	headers.Set("Location", fmt.Sprintf("/v1/projects/%d/devices/%d", project.ID, device.ID))
	err = app.writeJSON(w, http.StatusCreated, envelope{"data": device, "api_key": key}, headers)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) loadDevice(w http.ResponseWriter, r *http.Request, projectID int64) (*data.Device, bool) {
	id, err := app.readInt64Param(r, "device_id")
	if err != nil {
		app.notFoundResponse(w, r)
		return nil, false
	}
	device, err := app.models.Devices.Get(r.Context(), id, projectID)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return nil, false
	}
	return device, true
}

func (app *application) updateDeviceHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}
	device, ok := app.loadDevice(w, r, project.ID)
	if !ok {
		return
	}

	var input struct {
		Name     optional[string] `json:"name"`
		IsActive *bool            `json:"is_active"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}
	if input.Name.Set {
		device.Name = input.Name.Value
	}
	if input.IsActive != nil {
		device.IsActive = *input.IsActive
	}

	v := validator.New()
	if data.ValidateDevice(v, device); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}
	err := app.models.Devices.Update(r.Context(), device)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"data": device}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// rotateDeviceKeyHandler issues a new API key; the old one stops working.
func (app *application) rotateDeviceKeyHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}
	device, ok := app.loadDevice(w, r, project.ID)
	if !ok {
		return
	}

	key, keyHash, err := data.NewDeviceKey()
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	err = app.models.Devices.RotateKey(r.Context(), device.ID, project.ID, keyHash)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"data": device, "api_key": key}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) deleteDeviceHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}
	id, err := app.readInt64Param(r, "device_id")
	if err != nil {
		app.notFoundResponse(w, r)
		return
	}
	err = app.models.Devices.Delete(r.Context(), id, project.ID)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"message": "device deleted successfully"}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}
