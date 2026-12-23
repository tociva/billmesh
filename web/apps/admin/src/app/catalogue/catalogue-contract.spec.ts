import { provideHttpClient, withInterceptors } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { CatalogueAdminService } from '@billmesh/api-client';
import {
  BrowserSessionStateService,
  browserSessionInterceptor,
  type BrowserSession,
} from '@billmesh/auth';
import { AppConfigStore, type AppConfig } from '@billmesh/config';
import {
  DEFAULT_BILLING_POLICY,
  type CatalogueTransfer,
} from '@billmesh/domain';

const config: AppConfig = {
  apiBaseUrl: 'https://api-local.billme.sh/api/v1',
  auth: { bffBaseUrl: 'https://api-local.billme.sh/api/v1/auth/admin' },
};

const session: BrowserSession = {
  authenticated: true,
  context: { application: '', environment: '', organization_id: '' },
  csrfToken: 'admin-csrf',
  expiresAt: new Date(Date.now() + 60_000).toISOString(),
  user: {
    email: 'admin@example.test',
    name: 'Admin User',
    subject: 'admin-1',
  },
};

describe('CatalogueAdminService', () => {
  let catalogue: CatalogueAdminService;
  let requests: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(withInterceptors([browserSessionInterceptor])),
        provideHttpClientTesting(),
        {
          provide: AppConfigStore,
          useValue: {
            activeApiBaseUrl: () => config.apiBaseUrl,
            config: () => config,
          },
        },
      ],
    });
    TestBed.inject(BrowserSessionStateService).set(session);
    catalogue = TestBed.inject(CatalogueAdminService);
    requests = TestBed.inject(HttpTestingController);
  });

  afterEach(() => requests.verify());

  it('ADMUI-001 sends Product filters and detail calls', () => {
    catalogue.getProductPolicyMetadata().subscribe();
    requests
      .expectOne(
        'https://api-local.billme.sh/api/v1/admin/product-policy-metadata',
      )
      .flush({ schema_version: 1, defaults: {}, options: {}, constraints: {} });

    catalogue
      .listProducts({
        status: 'archived',
        query: 'invoice api',
        limit: 25,
        offset: 50,
      })
      .subscribe();
    const list = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/products?status=archived&query=invoice+api&limit=25&offset=50',
    );
    expect(list.request.method).toBe('GET');
    expect(list.request.withCredentials).toBe(true);
    expect(list.request.headers.has('X-CSRF-Token')).toBe(false);
    list.flush({ items: [], total: 0, limit: 25, offset: 50 });

    catalogue.getProduct('product-1').subscribe();
    requests
      .expectOne('https://api-local.billme.sh/api/v1/admin/products/product-1')
      .flush({});
  });

  it('ADMUI-001 creates and patches Products with CSRF', () => {
    catalogue
      .createProduct({ slug: 'invoice-api', name: 'Invoice API' })
      .subscribe();
    const create = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/products',
    );
    expect(create.request.method).toBe('POST');
    expect(create.request.headers.get('X-CSRF-Token')).toBe('admin-csrf');
    expect(create.request.withCredentials).toBe(true);
    create.flush({});

    catalogue
      .updateProduct('product-1', { version: 3, active: false })
      .subscribe();
    const update = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/products/product-1',
    );
    expect(update.request.method).toBe('PATCH');
    expect(update.request.body).toEqual({ version: 3, active: false });
    expect(update.request.headers.get('X-CSRF-Token')).toBe('admin-csrf');
    update.flush({});
  });

  it('lists and updates versioned checkout configurations', () => {
    catalogue.listProductCheckoutConfigurations('product/unsafe').subscribe();
    const list = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/products/product%2Funsafe/checkout-configurations',
    );
    expect(list.request.method).toBe('GET');
    list.flush([]);

    catalogue
      .putProductCheckoutConfiguration('product-1', 'development/local', {
        environment: 'development/local',
        base_url: 'https://api-dev.billme.sh',
        return_urls: ['https://app-dev.daybook.cloud/checkout-return'],
        expected_version: 3,
      })
      .subscribe();
    const update = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/products/product-1/checkout-configurations/development%2Flocal',
    );
    expect(update.request.method).toBe('PUT');
    expect(update.request.body).toEqual({
      environment: 'development/local',
      base_url: 'https://api-dev.billme.sh',
      return_urls: ['https://app-dev.daybook.cloud/checkout-return'],
      expected_version: 3,
    });
    expect(update.request.headers.get('X-CSRF-Token')).toBe('admin-csrf');
    update.flush({});
  });

  it('ADMUI-002 sends nested Plan list, create, detail, and update calls', () => {
    catalogue.listPlans('product/unsafe', { status: 'inactive' }).subscribe();
    requests
      .expectOne(
        'https://api-local.billme.sh/api/v1/admin/products/product%2Funsafe/plans?status=inactive',
      )
      .flush({ items: [], total: 0, limit: 50, offset: 0 });

    catalogue
      .createPlan('product-1', {
        slug: 'professional',
        plan_family_id: 'professional',
        name: 'Professional',
        price_minor: 9900,
        currency: 'INR',
        included_credits: 100,
        entitlements: { reports: true },
        entitlement_schema_version: 2,
        billing_interval: 'monthly',
      })
      .subscribe();
    const create = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/products/product-1/plans',
    );
    expect(create.request.method).toBe('POST');
    expect(create.request.body.plan_family_id).toBe('professional');
    expect(create.request.body.entitlement_schema_version).toBe(2);
    expect(create.request.headers.get('X-CSRF-Token')).toBe('admin-csrf');
    create.flush({});

    catalogue.getPlan('plan-1').subscribe();
    requests
      .expectOne('https://api-local.billme.sh/api/v1/admin/plans/plan-1')
      .flush({});

    catalogue
      .updatePlan('plan-1', {
        version: 2,
        plan_family_id: 'professional',
        active: false,
      })
      .subscribe();
    const update = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/plans/plan-1',
    );
    expect(update.request.method).toBe('PATCH');
    expect(update.request.body.plan_family_id).toBe('professional');
    expect(update.request.headers.get('X-CSRF-Token')).toBe('admin-csrf');
    update.flush({});
  });

  it('exports, validates, and atomically imports catalogue transfers', () => {
    const transfer: CatalogueTransfer = {
      schema_version: 5,
      exported_at: '2026-10-09T00:00:00.000Z',
      products: [
        {
          slug: 'daybook',
          name: 'Daybook',
          description: 'Daybook catalogue',
          checkout_branding: {
            display_name: 'Daybook',
            logo_url: null,
            accent_color: '#3157D5',
          },
          entitlement_schema: { fields: [] },
          billing_policy: DEFAULT_BILLING_POLICY,
          active: true,
          plans: [],
          credit_packs: [],
          delegated_access: [],
          checkout_configurations: [
            {
              environment: 'development',
              base_url: 'https://api-dev.billme.sh',
              return_urls: [
                'https://app-dev.daybook.cloud/app/management/subscription/payment-success',
              ],
            },
          ],
        },
      ],
    };

    catalogue.exportCatalogue().subscribe();
    const exportRequest = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/catalogue/export',
    );
    expect(exportRequest.request.method).toBe('GET');
    exportRequest.flush(transfer);

    catalogue.validateCatalogueImport(transfer).subscribe();
    const validateRequest = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/catalogue/import/validate',
    );
    expect(validateRequest.request.method).toBe('POST');
    expect(validateRequest.request.body).toEqual(transfer);
    expect(validateRequest.request.headers.get('X-CSRF-Token')).toBe(
      'admin-csrf',
    );
    validateRequest.flush({
      valid: true,
      schema_version: 5,
      products: 1,
      plans: 0,
      credit_packs: 0,
      delegated_access: 0,
      checkout_configurations: 1,
      issues: [],
    });

    catalogue.importCatalogue(transfer).subscribe();
    const importRequest = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/catalogue/import',
    );
    expect(importRequest.request.method).toBe('POST');
    expect(importRequest.request.body).toEqual(transfer);
    expect(importRequest.request.headers.get('X-CSRF-Token')).toBe(
      'admin-csrf',
    );
    importRequest.flush({
      schema_version: 5,
      products: 1,
      plans: 0,
      credit_packs: 0,
      delegated_access: 0,
      checkout_configurations: 1,
    });
  });

  it('configures delegated access for an existing product', () => {
    const delegation = {
      environment: 'development',
      expected_version: 0,
      enabled: true,
      authorizer_client_id: 'daybook-billmesh-authorizer-dev',
      actors: [
        {
          client_id: 'daybook-billmesh-user-dev',
          profile: 'billing',
          actor_type: 'user',
          enabled: true,
        },
        {
          client_id: 'daybook-billmesh-runtime-dev',
          profile: 'runtime',
          actor_type: 'service',
          enabled: true,
        },
      ],
    } as const;

    catalogue.listProductDelegatedAccess('product/1').subscribe();
    const list = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/products/product%2F1/delegated-access',
    );
    expect(list.request.method).toBe('GET');
    list.flush([]);

    catalogue
      .putProductDelegatedAccess('product/1', 'development', delegation)
      .subscribe();
    const put = requests.expectOne(
      'https://api-local.billme.sh/api/v1/admin/products/product%2F1/delegated-access/development',
    );
    expect(put.request.method).toBe('PUT');
    expect(put.request.body).toEqual(delegation);
    put.flush({ ...delegation, product_id: 'product/1', version: 1 });
  });
});
