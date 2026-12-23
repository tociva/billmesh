package app

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tociva/billmesh/internal/auth"
	"github.com/tociva/billmesh/internal/products"
)

type productRecord struct {
	ID                       uuid.UUID                  `json:"id"`
	Slug                     string                     `json:"slug"`
	Name                     string                     `json:"name"`
	Description              string                     `json:"description"`
	CheckoutBranding         products.CheckoutBranding  `json:"checkout_branding"`
	EntitlementSchema        products.EntitlementSchema `json:"entitlement_schema"`
	EntitlementSchemaVersion int64                      `json:"entitlement_schema_version"`
	BillingPolicy            products.BillingPolicy     `json:"billing_policy"`
	BillingPolicyVersion     int64                      `json:"billing_policy_version"`
	Active                   bool                       `json:"active"`
	Version                  int64                      `json:"version"`
	CreatedAt                time.Time                  `json:"created_at"`
	UpdatedAt                time.Time                  `json:"updated_at"`
}

type planRecord struct {
	ID              uuid.UUID      `json:"id"`
	ProductID       uuid.UUID      `json:"product_id"`
	Product         string         `json:"product"`
	Slug            string         `json:"slug"`
	PlanFamilyID    string         `json:"plan_family_id"`
	Name            string         `json:"name"`
	Description     string         `json:"description"`
	PriceMinor      int64          `json:"price_minor"`
	Currency        string         `json:"currency"`
	IncludedCredits int64          `json:"included_credits"`
	Entitlements    map[string]any `json:"entitlements"`
	BillingInterval string         `json:"billing_interval"`
	BillingModel    string         `json:"billing_model"`
	Selectable      bool           `json:"selectable"`
	Default         bool           `json:"default_for_product"`
	CheckoutEnabled bool           `json:"checkout_enabled"`
	EffectiveFrom   time.Time      `json:"effective_from"`
	EffectiveTo     *time.Time     `json:"effective_to"`
	Active          bool           `json:"active"`
	Version         int64          `json:"version"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

type cataloguePageResponse[T any] struct {
	Items  []T   `json:"items"`
	Total  int64 `json:"total"`
	Limit  int   `json:"limit"`
	Offset int   `json:"offset"`
}

func (a *API) requireCatalogueAdmin(action, resourceType string, next http.HandlerFunc) http.HandlerFunc {
	return a.requireAdmin(action, resourceType, func(w http.ResponseWriter, r *http.Request) {
		claims, _ := auth.FromContext(r.Context())
		if strings.HasPrefix(claims.Subject, "service:") {
			a.auditDeniedAdmin(r, action, resourceType, r.URL.Path, "interactive_admin_required")
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		next(w, r)
	})
}

func productState(value productRecord) map[string]any {
	return map[string]any{
		"id": value.ID, "slug": value.Slug, "name": value.Name,
		"description": value.Description, "checkout_branding": value.CheckoutBranding, "entitlement_schema": value.EntitlementSchema,
		"entitlement_schema_version": value.EntitlementSchemaVersion,
		"billing_policy":             value.BillingPolicy, "billing_policy_version": value.BillingPolicyVersion,
		"active": value.Active, "version": value.Version,
	}
}

func planState(value planRecord) map[string]any {
	return map[string]any{
		"id": value.ID, "product_id": value.ProductID, "slug": value.Slug, "plan_family_id": value.PlanFamilyID,
		"name": value.Name, "description": value.Description,
		"price_minor": value.PriceMinor, "currency": value.Currency,
		"included_credits": value.IncludedCredits, "entitlements": value.Entitlements,
		"billing_interval": value.BillingInterval, "billing_model": value.BillingModel,
		"selectable": value.Selectable, "default_for_product": value.Default,
		"checkout_enabled": value.CheckoutEnabled, "effective_from": value.EffectiveFrom,
		"effective_to": value.EffectiveTo, "active": value.Active, "version": value.Version,
	}
}

func cataloguePage(r *http.Request) (int, int, bool) {
	limit := 50
	offset := 0
	var err error
	if raw := r.URL.Query().Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 200 {
			return 0, 0, false
		}
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 {
			return 0, 0, false
		}
	}
	return limit, offset, true
}

func catalogueStatus(r *http.Request) (string, bool) {
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "all"
	}
	return status, status == "all" || status == "active" || status == "archived" || status == "inactive"
}

func catalogueQuery(r *http.Request) (string, bool) {
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	return query, len(query) <= 120
}

func catalogueSort(r *http.Request, allowed map[string]string, fallback string) (string, bool) {
	sortKey := r.URL.Query().Get("sort")
	if sortKey == "" {
		sortKey = fallback
	}
	column, ok := allowed[sortKey]
	if !ok {
		return "", false
	}
	direction := strings.ToLower(r.URL.Query().Get("direction"))
	if direction == "" {
		direction = "asc"
	}
	if direction != "asc" && direction != "desc" {
		return "", false
	}
	return column + " " + strings.ToUpper(direction), true
}

func (a *API) writeCatalogueAudit(ctx context.Context, tx pgx.Tx, action, resourceType string, resourceID uuid.UUID, before, after map[string]any) error {
	claims, ok := auth.FromContext(ctx)
	if !ok {
		return errors.New("missing audit actor")
	}
	actorType := "user"
	if strings.HasPrefix(claims.Subject, "service:") {
		actorType = "service"
	}
	_, err := tx.Exec(ctx, `INSERT INTO audit_log(actor_subject,actor_type,action,resource_type,resource_id,before_state,after_state)
		VALUES($1,$2,$3,$4,$5,$6,$7)`, claims.Subject, actorType, action, resourceType, resourceID.String(), before, after)
	return err
}

func (a *API) createProduct(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Slug              string                                `json:"slug"`
		Name              string                                `json:"name"`
		Description       string                                `json:"description"`
		CheckoutBranding  products.CheckoutBranding             `json:"checkout_branding"`
		EntitlementSchema products.EntitlementSchema            `json:"entitlement_schema"`
		BillingPolicy     *products.BillingPolicy               `json:"billing_policy"`
		DelegatedAccess   []productDelegationConfigurationInput `json:"delegated_access"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Slug = strings.TrimSpace(in.Slug)
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.CheckoutBranding = products.NormalizeCheckoutBranding(in.Name, in.CheckoutBranding)
	if in.EntitlementSchema.Fields == nil {
		in.EntitlementSchema.Fields = []products.EntitlementField{}
	}
	if err := products.ValidateProduct(in.Slug, in.Name, in.Description); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := products.ValidateCheckoutBranding(in.Name, in.CheckoutBranding); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := products.ValidateEntitlementSchema(in.EntitlementSchema); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	billingPolicy := products.DefaultBillingPolicy()
	if in.BillingPolicy != nil {
		billingPolicy = *in.BillingPolicy
	}
	if err := products.ValidateBillingPolicy(billingPolicy); err != nil {
		writeCodedError(w, http.StatusBadRequest, "invalid_billing_policy", err.Error())
		return
	}
	normalizedDelegatedAccess, err := normalizeAndValidateDelegationConfigurations(in.DelegatedAccess, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid delegated_access: "+err.Error())
		return
	}
	in.DelegatedAccess = normalizedDelegatedAccess
	var created productRecord
	err = pgx.BeginFunc(r.Context(), a.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `INSERT INTO products(slug,name,description,checkout_branding,entitlement_schema,billing_policy)
			VALUES($1,$2,$3,$4,$5,$6) RETURNING id,slug,name,description,checkout_branding,entitlement_schema,entitlement_schema_version,billing_policy,billing_policy_version,active,version,created_at,updated_at`,
			in.Slug, in.Name, in.Description, in.CheckoutBranding, in.EntitlementSchema, billingPolicy).Scan(&created.ID, &created.Slug, &created.Name, &created.Description, &created.CheckoutBranding,
			&created.EntitlementSchema, &created.EntitlementSchemaVersion, &created.BillingPolicy, &created.BillingPolicyVersion,
			&created.Active, &created.Version, &created.CreatedAt, &created.UpdatedAt); err != nil {
			return err
		}
		for _, configuration := range in.DelegatedAccess {
			if _, err := configureProductDelegation(r.Context(), tx, created.ID, configuration); err != nil {
				return err
			}
		}
		return a.writeCatalogueAudit(r.Context(), tx, "product.create", "product", created.ID, nil, productState(created))
	})
	if err != nil {
		writeDBError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (a *API) listAdminProducts(w http.ResponseWriter, r *http.Request) {
	limit, offset, valid := cataloguePage(r)
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid pagination")
		return
	}
	status, valid := catalogueStatus(r)
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid product status")
		return
	}
	query, valid := catalogueQuery(r)
	if !valid {
		writeError(w, http.StatusBadRequest, "query is too long")
		return
	}
	orderBy, valid := catalogueSort(r, map[string]string{
		"slug": "slug", "name": "name", "status": "active", "created_at": "created_at", "updated_at": "updated_at",
	}, "slug")
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid product sort")
		return
	}
	var total int64
	if err := a.pool.QueryRow(r.Context(), `SELECT count(*) FROM products
		WHERE ($1='' OR slug ILIKE '%' || $1 || '%' OR name ILIKE '%' || $1 || '%' OR description ILIKE '%' || $1 || '%')
		AND ($2='all' OR ($2='active' AND active) OR ($2 IN ('archived','inactive') AND NOT active))`, query, status).Scan(&total); err != nil {
		writeDBError(w, err)
		return
	}
	rows, err := a.pool.Query(r.Context(), `SELECT id,slug,name,description,checkout_branding,entitlement_schema,entitlement_schema_version,billing_policy,billing_policy_version,active,version,created_at,updated_at
		FROM products
		WHERE ($1='' OR slug ILIKE '%' || $1 || '%' OR name ILIKE '%' || $1 || '%' OR description ILIKE '%' || $1 || '%')
		AND ($2='all' OR ($2='active' AND active) OR ($2 IN ('archived','inactive') AND NOT active))
		ORDER BY `+orderBy+`,id LIMIT $3 OFFSET $4`, query, status, limit, offset)
	if err != nil {
		writeDBError(w, err)
		return
	}
	defer rows.Close()
	items := []productRecord{}
	for rows.Next() {
		var item productRecord
		if err := rows.Scan(&item.ID, &item.Slug, &item.Name, &item.Description, &item.CheckoutBranding, &item.EntitlementSchema, &item.EntitlementSchemaVersion,
			&item.BillingPolicy, &item.BillingPolicyVersion, &item.Active, &item.Version, &item.CreatedAt, &item.UpdatedAt); err != nil {
			writeDBError(w, err)
			return
		}
		item.CheckoutBranding = products.NormalizeCheckoutBranding(item.Name, item.CheckoutBranding)
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, cataloguePageResponse[productRecord]{
		Items: items, Total: total, Limit: limit, Offset: offset,
	})
}

func (a *API) getAdminProduct(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid product id")
		return
	}
	var item productRecord
	err = a.pool.QueryRow(r.Context(), `SELECT id,slug,name,description,checkout_branding,entitlement_schema,entitlement_schema_version,billing_policy,billing_policy_version,active,version,created_at,updated_at FROM products WHERE id=$1`, id).
		Scan(&item.ID, &item.Slug, &item.Name, &item.Description, &item.CheckoutBranding, &item.EntitlementSchema, &item.EntitlementSchemaVersion,
			&item.BillingPolicy, &item.BillingPolicyVersion, &item.Active, &item.Version, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		writeDBError(w, err)
		return
	}
	item.CheckoutBranding = products.NormalizeCheckoutBranding(item.Name, item.CheckoutBranding)
	writeJSON(w, http.StatusOK, item)
}

func (a *API) updateAdminProduct(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid product id")
		return
	}
	var in struct {
		Name              *string                                `json:"name"`
		Description       *string                                `json:"description"`
		CheckoutBranding  *products.CheckoutBranding             `json:"checkout_branding"`
		EntitlementSchema *products.EntitlementSchema            `json:"entitlement_schema"`
		BillingPolicy     *products.BillingPolicy                `json:"billing_policy"`
		Active            *bool                                  `json:"active"`
		DelegatedAccess   *[]productDelegationConfigurationInput `json:"delegated_access"`
		Version           int64                                  `json:"version"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Version < 1 {
		writeError(w, http.StatusBadRequest, "version is required")
		return
	}
	if in.BillingPolicy != nil {
		if err := products.ValidateBillingPolicy(*in.BillingPolicy); err != nil {
			writeCodedError(w, http.StatusBadRequest, "invalid_billing_policy", err.Error())
			return
		}
	}
	if in.DelegatedAccess != nil {
		normalized, err := normalizeAndValidateDelegationConfigurations(*in.DelegatedAccess, false)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid delegated_access: "+err.Error())
			return
		}
		in.DelegatedAccess = &normalized
	}
	var updated productRecord
	err = pgx.BeginFunc(r.Context(), a.pool, func(tx pgx.Tx) error {
		var before productRecord
		if err := tx.QueryRow(r.Context(), `SELECT id,slug,name,description,checkout_branding,entitlement_schema,entitlement_schema_version,billing_policy,billing_policy_version,active,version,created_at,updated_at FROM products WHERE id=$1 FOR UPDATE`, id).
			Scan(&before.ID, &before.Slug, &before.Name, &before.Description, &before.CheckoutBranding, &before.EntitlementSchema, &before.EntitlementSchemaVersion,
				&before.BillingPolicy, &before.BillingPolicyVersion, &before.Active, &before.Version, &before.CreatedAt, &before.UpdatedAt); err != nil {
			return err
		}
		if before.Version != in.Version {
			return errCatalogueVersionConflict
		}
		name := before.Name
		description := before.Description
		active := before.Active
		entitlementSchema := before.EntitlementSchema
		billingPolicy := before.BillingPolicy
		checkoutBranding := before.CheckoutBranding
		if in.Name != nil {
			name = strings.TrimSpace(*in.Name)
		}
		if in.Description != nil {
			description = strings.TrimSpace(*in.Description)
		}
		if in.Active != nil {
			active = *in.Active
		}
		if in.EntitlementSchema != nil {
			entitlementSchema = *in.EntitlementSchema
			if entitlementSchema.Fields == nil {
				entitlementSchema.Fields = []products.EntitlementField{}
			}
		}
		if in.BillingPolicy != nil {
			billingPolicy = *in.BillingPolicy
		}
		if in.CheckoutBranding != nil {
			checkoutBranding = *in.CheckoutBranding
		}
		checkoutBranding = products.NormalizeCheckoutBranding(name, checkoutBranding)
		if err := products.ValidateProduct(before.Slug, name, description); err != nil {
			return catalogueValidationError{err.Error()}
		}
		if err := products.ValidateEntitlementSchema(entitlementSchema); err != nil {
			return catalogueValidationError{err.Error()}
		}
		if err := products.ValidateBillingPolicy(billingPolicy); err != nil {
			return catalogueValidationError{err.Error()}
		}
		if err := products.ValidateCheckoutBranding(name, checkoutBranding); err != nil {
			return catalogueValidationError{err.Error()}
		}
		schemaChanged := !reflect.DeepEqual(entitlementSchema, before.EntitlementSchema)
		policyChanged := !reflect.DeepEqual(billingPolicy, before.BillingPolicy)
		if schemaChanged {
			rows, err := tx.Query(r.Context(), `SELECT entitlements FROM plans WHERE product_id=$1`, id)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var entitlements map[string]any
				if err := rows.Scan(&entitlements); err != nil {
					return err
				}
				if err := products.ValidateStoredEntitlements(entitlementSchema, entitlements); err != nil {
					return catalogueValidationError{"schema is incompatible with an existing plan: " + err.Error()}
				}
			}
			if err := rows.Err(); err != nil {
				return err
			}
		}
		brandingChanged := !reflect.DeepEqual(checkoutBranding, before.CheckoutBranding)
		productChanged := name != before.Name || description != before.Description || active != before.Active || schemaChanged || policyChanged || brandingChanged
		if !active && in.DelegatedAccess != nil {
			for _, configuration := range *in.DelegatedAccess {
				if configuration.Enabled {
					return catalogueValidationError{"archived products cannot enable delegated access"}
				}
			}
		}
		if !productChanged {
			updated = before
		} else if err := tx.QueryRow(r.Context(), `UPDATE products SET name=$2,description=$3,active=$4,entitlement_schema=$5,
			entitlement_schema_version=entitlement_schema_version+CASE WHEN $6 THEN 1 ELSE 0 END,billing_policy=$7,
			billing_policy_version=billing_policy_version+CASE WHEN $8 THEN 1 ELSE 0 END,checkout_branding=$9,version=version+1,updated_at=now()
			WHERE id=$1 RETURNING id,slug,name,description,checkout_branding,entitlement_schema,entitlement_schema_version,billing_policy,billing_policy_version,active,version,created_at,updated_at`,
			id, name, description, active, entitlementSchema, schemaChanged, billingPolicy, policyChanged, checkoutBranding).
			Scan(&updated.ID, &updated.Slug, &updated.Name, &updated.Description, &updated.CheckoutBranding, &updated.EntitlementSchema, &updated.EntitlementSchemaVersion,
				&updated.BillingPolicy, &updated.BillingPolicyVersion, &updated.Active, &updated.Version, &updated.CreatedAt, &updated.UpdatedAt); err != nil {
			return err
		}
		if in.DelegatedAccess != nil {
			for _, configuration := range *in.DelegatedAccess {
				if _, err := configureProductDelegation(r.Context(), tx, id, configuration); err != nil {
					return err
				}
			}
		}
		if before.Active && !updated.Active {
			if _, err := tx.Exec(r.Context(), `SELECT disable_product_delegation($1)`, id); err != nil {
				return err
			}
		}
		if !productChanged {
			return nil
		}
		return a.writeCatalogueAudit(r.Context(), tx, "product.update", "product", id, productState(before), productState(updated))
	})
	if errors.Is(err, errCatalogueVersionConflict) {
		writeError(w, http.StatusConflict, "product was modified by another request")
		return
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "40001" {
		writeError(w, http.StatusConflict, "delegation configuration changed; reload and retry")
		return
	}
	var validation catalogueValidationError
	if errors.As(err, &validation) {
		writeError(w, http.StatusBadRequest, validation.Error())
		return
	}
	if err != nil {
		writeDBError(w, err)
		return
	}
	updated.CheckoutBranding = products.NormalizeCheckoutBranding(updated.Name, updated.CheckoutBranding)
	writeJSON(w, http.StatusOK, updated)
}

func (a *API) productPolicyMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, products.BillingPolicyContract())
}

func (a *API) listAdminPlans(w http.ResponseWriter, r *http.Request) {
	productID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid product id")
		return
	}
	limit, offset, valid := cataloguePage(r)
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid pagination")
		return
	}
	status, valid := catalogueStatus(r)
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid plan status")
		return
	}
	query, valid := catalogueQuery(r)
	if !valid {
		writeError(w, http.StatusBadRequest, "query is too long")
		return
	}
	orderBy, valid := catalogueSort(r, map[string]string{
		"slug": "p.slug", "name": "p.name", "price": "p.price_minor", "status": "p.active", "created_at": "p.created_at", "updated_at": "p.updated_at",
	}, "price")
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid plan sort")
		return
	}
	var total int64
	if err := a.pool.QueryRow(r.Context(), `SELECT count(*) FROM plans p
		WHERE p.product_id=$1
		AND ($2='all' OR ($2='active' AND p.active) OR ($2 IN ('archived','inactive') AND NOT p.active))
		AND ($3='' OR p.slug ILIKE '%' || $3 || '%' OR p.name ILIKE '%' || $3 || '%' OR p.currency ILIKE '%' || $3 || '%')`, productID, status, query).Scan(&total); err != nil {
		writeDBError(w, err)
		return
	}
	rows, err := a.pool.Query(r.Context(), `SELECT p.id,p.product_id,pr.slug,p.slug,p.plan_family_id,p.name,p.description,p.price_minor,p.currency,p.included_credits,
		p.entitlements,p.billing_interval,p.billing_model,p.selectable,p.default_for_product,p.checkout_enabled,p.effective_from,p.effective_to,p.active,p.version,p.created_at,p.updated_at
		FROM plans p JOIN products pr ON pr.id=p.product_id
		WHERE p.product_id=$1 AND ($2='all' OR ($2='active' AND p.active) OR ($2 IN ('archived','inactive') AND NOT p.active))
		AND ($3='' OR p.slug ILIKE '%' || $3 || '%' OR p.name ILIKE '%' || $3 || '%' OR p.currency ILIKE '%' || $3 || '%')
		ORDER BY `+orderBy+`,p.slug,p.id LIMIT $4 OFFSET $5`, productID, status, query, limit, offset)
	if err != nil {
		writeDBError(w, err)
		return
	}
	defer rows.Close()
	items := []planRecord{}
	for rows.Next() {
		item, err := scanPlan(rows)
		if err != nil {
			writeDBError(w, err)
			return
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, cataloguePageResponse[planRecord]{
		Items: items, Total: total, Limit: limit, Offset: offset,
	})
}

func (a *API) getAdminPlan(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid plan id")
		return
	}
	row := a.pool.QueryRow(r.Context(), `SELECT p.id,p.product_id,pr.slug,p.slug,p.plan_family_id,p.name,p.description,p.price_minor,p.currency,p.included_credits,
		p.entitlements,p.billing_interval,p.billing_model,p.selectable,p.default_for_product,p.checkout_enabled,p.effective_from,p.effective_to,p.active,p.version,p.created_at,p.updated_at
		FROM plans p JOIN products pr ON pr.id=p.product_id WHERE p.id=$1`, id)
	item, err := scanPlan(row)
	if err != nil {
		writeDBError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

type rowScanner interface {
	Scan(...any) error
}

func scanPlan(row rowScanner) (planRecord, error) {
	var item planRecord
	err := row.Scan(&item.ID, &item.ProductID, &item.Product, &item.Slug, &item.PlanFamilyID, &item.Name, &item.Description, &item.PriceMinor, &item.Currency,
		&item.IncludedCredits, &item.Entitlements, &item.BillingInterval, &item.BillingModel, &item.Selectable, &item.Default,
		&item.CheckoutEnabled, &item.EffectiveFrom, &item.EffectiveTo, &item.Active, &item.Version, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

var errCatalogueVersionConflict = errors.New("catalogue version conflict")
var errEntitlementSchemaVersionConflict = errors.New("entitlement schema version conflict")

type catalogueValidationError struct{ message string }

func (e catalogueValidationError) Error() string { return e.message }

type entitlementValidationError struct{ message string }

func (e entitlementValidationError) Error() string { return e.message }
