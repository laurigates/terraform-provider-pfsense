package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// resourceMapper supplies the per-resource specifics that envelopeResource
// needs. M is the generated Terraform model struct for the resource.
//
// Every pfSense REST API v2 object resource shares the same CRUD shape:
// POST/PATCH the endpoint with a JSON body, GET/DELETE by an `id` query
// parameter, and the response `data` is the object. The mapper isolates the
// four things that vary between resources: the type-name suffix, the generated
// schema, the endpoint path, and the model<->wire conversions (including the
// object id accessors).
type resourceMapper[M any] interface {
	// typeNameSuffix is appended to the provider type name, e.g.
	// "_firewall_alias" -> pfsense_firewall_alias.
	typeNameSuffix() string
	// schema returns the generated resource schema.
	schema(context.Context) rschema.Schema
	// apiPath is the REST endpoint, e.g. "/api/v2/firewall/alias".
	apiPath() string
	// toBody converts a plan model to the JSON request body. On update, id is
	// non-nil and the mapper must stamp it onto the body (PATCH targets by id);
	// on create, id is nil and the body omits it.
	toBody(ctx context.Context, m *M, id *int64, diags *diag.Diagnostics) any
	// fromData converts an unwrapped API `data` payload to a model.
	fromData(ctx context.Context, data json.RawMessage, diags *diag.Diagnostics) *M
	// id reads the object id from a model.
	id(*M) types.Int64
	// setID writes the object id onto a model.
	setID(*M, types.Int64)
	// applyPath is the endpoint that applies staged changes for this resource,
	// e.g. "/api/v2/firewall/apply". Return "" for resources that need no apply
	// step.
	applyPath() string
	// applyImmediately reads the apply_immediately attribute from a model.
	applyImmediately(*M) types.Bool
	// setApplyImmediately writes the apply_immediately attribute onto a model.
	// The API never echoes it, so the helper carries it from plan/prior-state
	// into the model produced from an API response.
	setApplyImmediately(*M, types.Bool)
}

// envelopeResource is a generic resource.Resource implementing the shared
// envelope-CRUD lifecycle for any pfSense object resource. The resource-specific
// behaviour is provided by mapper.
type envelopeResource[M any] struct {
	client *Client
	mapper resourceMapper[M]
}

var (
	_ resource.Resource                = (*envelopeResource[struct{}])(nil)
	_ resource.ResourceWithConfigure   = (*envelopeResource[struct{}])(nil)
	_ resource.ResourceWithImportState = (*envelopeResource[struct{}])(nil)
)

func (r *envelopeResource[M]) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + r.mapper.typeNameSuffix()
}

func (r *envelopeResource[M]) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = r.mapper.schema(ctx)
}

func (r *envelopeResource[M]) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected provider data",
			fmt.Sprintf("expected *Client, got %T", req.ProviderData),
		)
		return
	}
	r.client = client
}

func (r *envelopeResource[M]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := r.mapper.toBody(ctx, &plan, nil, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	defer r.invalidateList()

	data, err := r.client.Do(ctx, http.MethodPost, r.mapper.apiPath(), nil, body)
	if err != nil {
		resp.Diagnostics.AddError("Error creating pfSense"+r.mapper.typeNameSuffix(), err.Error())
		return
	}

	state := r.mapper.fromData(ctx, data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	applyImmediately := r.mapper.applyImmediately(&plan)
	r.mapper.setApplyImmediately(state, applyImmediately)

	if err := r.applyIfRequested(ctx, applyImmediately); err != nil {
		resp.Diagnostics.AddError("Error applying pfSense"+r.mapper.typeNameSuffix()+" change", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *envelopeResource[M]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id, data, err := r.resolve(ctx, &state)
	if err != nil {
		if errors.Is(err, errObjectGone) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading pfSense"+r.mapper.typeNameSuffix(), err.Error())
		return
	}

	newState := r.mapper.fromData(ctx, data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// Record the id the object was found at: the read-one endpoint may not
	// echo it, and a keyed resource's id moves when earlier objects are deleted.
	r.mapper.setID(newState, types.Int64Value(id))
	// apply_immediately is provider-side config, not returned by the API. After
	// an import it is null; fill in the schema default (true) so the first plan
	// after an import does not show a change to it.
	applyImmediately := r.mapper.applyImmediately(&state)
	if applyImmediately.IsNull() || applyImmediately.IsUnknown() {
		applyImmediately = types.BoolValue(true)
	}
	r.mapper.setApplyImmediately(newState, applyImmediately)
	resp.Diagnostics.Append(resp.State.Set(ctx, newState)...)
}

func (r *envelopeResource[M]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	unlock := lockEndpoint(r.mapper.apiPath())
	defer unlock()
	defer r.invalidateList()

	// Resolve the current id first: PATCH targets by id, and a stale id would
	// overwrite whichever object now sits at that position.
	idVal, _, err := r.resolve(ctx, &state)
	if err != nil {
		resp.Diagnostics.AddError("Error updating pfSense"+r.mapper.typeNameSuffix(), err.Error())
		return
	}
	stateID := types.Int64Value(idVal)
	body := r.mapper.toBody(ctx, &plan, &idVal, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	data, err := r.client.Do(ctx, http.MethodPatch, r.mapper.apiPath(), nil, body)
	if err != nil {
		resp.Diagnostics.AddError("Error updating pfSense"+r.mapper.typeNameSuffix(), err.Error())
		return
	}

	newState := r.mapper.fromData(ctx, data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.mapper.id(newState).IsNull() {
		r.mapper.setID(newState, stateID)
	}
	applyImmediately := r.mapper.applyImmediately(&plan)
	r.mapper.setApplyImmediately(newState, applyImmediately)

	if err := r.applyIfRequested(ctx, applyImmediately); err != nil {
		resp.Diagnostics.AddError("Error applying pfSense"+r.mapper.typeNameSuffix()+" change", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, newState)...)
}

func (r *envelopeResource[M]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	unlock := lockEndpoint(r.mapper.apiPath())
	defer unlock()
	defer r.invalidateList()

	// Resolve the current id first, so a stale id never deletes another object.
	id, _, err := r.resolve(ctx, &state)
	if err != nil {
		if errors.Is(err, errObjectGone) {
			return // already gone
		}
		resp.Diagnostics.AddError("Error deleting pfSense"+r.mapper.typeNameSuffix(), err.Error())
		return
	}
	query := url.Values{"id": []string{strconv.FormatInt(id, 10)}}
	_, err = r.client.Do(ctx, http.MethodDelete, r.mapper.apiPath(), query, nil)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound {
			return // already gone
		}
		resp.Diagnostics.AddError("Error deleting pfSense"+r.mapper.typeNameSuffix(), err.Error())
		return
	}

	if err := r.applyIfRequested(ctx, r.mapper.applyImmediately(&state)); err != nil {
		resp.Diagnostics.AddError("Error applying pfSense"+r.mapper.typeNameSuffix()+" deletion", err.Error())
	}
}

// endpointLocks holds one mutex per object endpoint. Tofu runs resources in
// parallel, and a delete renumbers every later object, so another resource's
// update or delete could resolve an id and then write to it after it moved.
// Update and Delete hold the lock from resolve until the write is applied.
// The map is package-level because the framework may build a new resource
// value per request. Changes made outside the provider are not covered.
var endpointLocks sync.Map

func lockEndpoint(apiPath string) (unlock func()) {
	v, _ := endpointLocks.LoadOrStore(apiPath, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// applyIfRequested applies staged pfSense changes when apply_immediately is
// true (its default) and the resource declares an apply endpoint. pfSense
// stages config writes; without this the change persists in config but never
// reaches the running firewall until applied.
func (r *envelopeResource[M]) applyIfRequested(ctx context.Context, applyImmediately types.Bool) error {
	path := r.mapper.applyPath()
	if path == "" {
		return nil
	}
	// Default to applying when the value is null/unknown (matches the schema
	// default of true).
	if !applyImmediately.IsNull() && !applyImmediately.IsUnknown() && !applyImmediately.ValueBool() {
		return nil
	}
	_, err := r.client.Do(ctx, http.MethodPost, path, nil, struct{}{})
	return err
}

// ImportState imports by the pfSense object id, e.g.
// `tofu import pfsense_firewall_alias.example 3`. A mapper implementing
// importIDMapper also accepts its own import ids (a rule's `tracker:<n>`);
// any other natural-key mapper accepts the bare key, e.g. `tofu import
// pfsense_firewall_alias.example web_ports`. Importing by key does not depend
// on the object's position.
func (r *envelopeResource[M]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err == nil {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
		return
	}
	if im, ok := any(r.mapper).(importIDMapper); ok {
		attrs, err := im.importAttrs(req.ID)
		if err != nil {
			resp.Diagnostics.AddError("Invalid import ID", err.Error())
			return
		}
		for name, v := range attrs {
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), v)...)
		}
		return
	}
	nk, keyed := any(r.mapper).(naturalKeyMapper[M])
	if keyed && req.ID != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(nk.naturalKeyAttr()), req.ID)...)
		return
	}
	expected := "a numeric pfSense object id"
	if keyed {
		expected += fmt.Sprintf(" or a non-empty %s", nk.naturalKeyAttr())
	}
	resp.Diagnostics.AddError(
		"Invalid import ID",
		fmt.Sprintf("expected %s, got %q", expected, req.ID),
	)
}
