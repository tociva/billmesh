import { Injectable, inject } from '@angular/core';
import type {
  BillingPolicyMetadata,
  CatalogueTransfer,
  CatalogueTransferImportResult,
  CatalogueTransferValidation,
  ProductCheckoutConfiguration,
  ProductCheckoutConfigurationInput,
  ProductDelegationConfiguration,
  ProductDelegationConfigurationInput,
  Plan,
  PlanCreate,
  PlanUpdate,
  PageResult,
  Product,
  ProductCreate,
  ProductUpdate,
} from '@billmesh/domain';
import type { Observable } from 'rxjs';
import { BillmeshApiClient } from './billmesh-api.client';

export interface ProductFilters {
  readonly status?: 'all' | 'active' | 'archived';
  readonly query?: string;
  readonly limit?: number;
  readonly offset?: number;
  readonly sort?: 'slug' | 'name' | 'status' | 'created_at' | 'updated_at';
  readonly direction?: 'asc' | 'desc';
}

export interface PlanFilters {
  readonly status?: 'all' | 'active' | 'inactive';
  readonly limit?: number;
  readonly offset?: number;
  readonly query?: string;
  readonly sort?:
    'slug' | 'name' | 'price' | 'status' | 'created_at' | 'updated_at';
  readonly direction?: 'asc' | 'desc';
}

@Injectable({ providedIn: 'root' })
export class CatalogueAdminService {
  private readonly api = inject(BillmeshApiClient);

  listProducts(filters: ProductFilters = {}): Observable<PageResult<Product>> {
    return this.api.get<PageResult<Product>>(
      `/admin/products${this.query({ status: filters.status, query: filters.query, limit: filters.limit, offset: filters.offset, sort: filters.sort, direction: filters.direction })}`,
    );
  }

  getProduct(id: string): Observable<Product> {
    return this.api.get<Product>(`/admin/products/${encodeURIComponent(id)}`);
  }

  getProductPolicyMetadata(): Observable<BillingPolicyMetadata> {
    return this.api.get<BillingPolicyMetadata>(
      '/admin/product-policy-metadata',
    );
  }

  exportCatalogue(): Observable<CatalogueTransfer> {
    return this.api.get<CatalogueTransfer>('/admin/catalogue/export');
  }

  validateCatalogueImport(
    input: CatalogueTransfer,
  ): Observable<CatalogueTransferValidation> {
    return this.api.post<CatalogueTransferValidation, CatalogueTransfer>(
      '/admin/catalogue/import/validate',
      input,
    );
  }

  importCatalogue(
    input: CatalogueTransfer,
  ): Observable<CatalogueTransferImportResult> {
    return this.api.post<CatalogueTransferImportResult, CatalogueTransfer>(
      '/admin/catalogue/import',
      input,
    );
  }

  listProductDelegatedAccess(
    productId: string,
  ): Observable<readonly ProductDelegationConfiguration[]> {
    return this.api.get<readonly ProductDelegationConfiguration[]>(
      `/admin/products/${encodeURIComponent(productId)}/delegated-access`,
    );
  }

  putProductDelegatedAccess(
    productId: string,
    environment: string,
    input: ProductDelegationConfigurationInput,
  ): Observable<ProductDelegationConfiguration> {
    return this.api.put<
      ProductDelegationConfiguration,
      ProductDelegationConfigurationInput
    >(
      `/admin/products/${encodeURIComponent(productId)}/delegated-access/${encodeURIComponent(environment)}`,
      input,
    );
  }

  listProductCheckoutConfigurations(
    productId: string,
  ): Observable<readonly ProductCheckoutConfiguration[]> {
    return this.api.get<readonly ProductCheckoutConfiguration[]>(
      `/admin/products/${encodeURIComponent(productId)}/checkout-configurations`,
    );
  }

  putProductCheckoutConfiguration(
    productId: string,
    environment: string,
    input: ProductCheckoutConfigurationInput,
  ): Observable<ProductCheckoutConfiguration> {
    return this.api.put<
      ProductCheckoutConfiguration,
      ProductCheckoutConfigurationInput
    >(
      `/admin/products/${encodeURIComponent(productId)}/checkout-configurations/${encodeURIComponent(environment)}`,
      input,
    );
  }

  createProduct(input: ProductCreate): Observable<Product> {
    return this.api.post<Product, ProductCreate>('/admin/products', input);
  }

  updateProduct(id: string, input: ProductUpdate): Observable<Product> {
    return this.api.patch<Product, ProductUpdate>(
      `/admin/products/${encodeURIComponent(id)}`,
      input,
    );
  }

  listPlans(
    productId: string,
    filters: PlanFilters = {},
  ): Observable<PageResult<Plan>> {
    return this.api.get<PageResult<Plan>>(
      `/admin/products/${encodeURIComponent(productId)}/plans${this.query({ status: filters.status, query: filters.query, limit: filters.limit, offset: filters.offset, sort: filters.sort, direction: filters.direction })}`,
    );
  }

  getPlan(id: string): Observable<Plan> {
    return this.api.get<Plan>(`/admin/plans/${encodeURIComponent(id)}`);
  }

  createPlan(productId: string, input: PlanCreate): Observable<Plan> {
    return this.api.post<Plan, PlanCreate>(
      `/admin/products/${encodeURIComponent(productId)}/plans`,
      input,
    );
  }

  updatePlan(id: string, input: PlanUpdate): Observable<Plan> {
    return this.api.patch<Plan, PlanUpdate>(
      `/admin/plans/${encodeURIComponent(id)}`,
      input,
    );
  }

  private query(
    values: Readonly<Record<string, string | number | undefined>>,
  ): string {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(values)) {
      if (value !== undefined && value !== '') {
        params.set(key, String(value));
      }
    }
    const encoded = params.toString();
    return encoded ? `?${encoded}` : '';
  }
}
