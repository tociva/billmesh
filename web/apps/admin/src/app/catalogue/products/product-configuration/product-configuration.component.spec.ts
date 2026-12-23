import { HttpErrorResponse } from '@angular/common/http';
import { TestBed, type ComponentFixture } from '@angular/core/testing';
import { ActivatedRoute, provideRouter, Router } from '@angular/router';
import { CatalogueAdminService } from '@billmesh/api-client';
import {
  DEFAULT_BILLING_POLICY,
  type BillingPolicyMetadata,
  type Product,
  type ProductCheckoutConfiguration,
  type ProductDelegationConfiguration,
} from '@billmesh/domain';
import { of, throwError } from 'rxjs';
import { ProductConfigurationComponent } from './product-configuration.component';

const metadata: BillingPolicyMetadata = {
  schema_version: 1,
  defaults: DEFAULT_BILLING_POLICY,
  constraints: {},
  options: {
    'customer.scope': ['identity', 'organization', 'external_customer'],
    'customer.ownership_change': ['retain', 'reevaluate'],
    'customer.ownership_transfer': [
      'unsupported',
      'retain',
      'preauthorized_recheck',
    ],
    'customer.ineligible_owner_action': ['reject', 'require_paid_checkout'],
    'onboarding.initial_plan': ['automatic_default', 'explicit_transition'],
    'onboarding.ineligible_action': [
      'reject',
      'restricted',
      'require_paid_checkout',
    ],
    'onboarding.deletion_retention': ['retain', 'anonymize'],
    'catalogue.access': ['public', 'application_token'],
    'catalogue.trial_conversion': [
      'expire',
      'require_checkout',
      'automatic_mandate',
    ],
    'lifecycle.paid_to_paid': ['checkout', 'mandate_proration', 'period_end'],
    'lifecycle.cancellation_default': ['period_end', 'immediate'],
    'lifecycle.immediate_cancel_refund': ['none', 'prorated', 'full'],
    'lifecycle.reactivation': ['resume', 'new_transition'],
    'lifecycle.over_limit': ['block_new', 'grace_period', 'reject_transition'],
    'lifecycle.renewal': ['provider_event', 'manual'],
    'lifecycle.dunning': ['none', 'grace_period'],
    'lifecycle.expiration': ['cancel', 'downgrade_to_default'],
    'lifecycle.refund_entitlements': ['retain', 'revoke'],
    'lifecycle.chargeback_entitlements': ['retain', 'revoke'],
    'checkout.presentation': ['redirect'],
    'checkout.confirmation': ['webhook'],
  },
};

const product: Product = {
  id: 'product-1',
  slug: 'invoice-api',
  name: 'Invoice API',
  description: '',
  checkout_branding: {
    display_name: 'Invoice API',
    logo_url: null,
    accent_color: '#3157D5',
  },
  entitlement_schema: { fields: [] },
  entitlement_schema_version: 1,
  billing_policy: DEFAULT_BILLING_POLICY,
  billing_policy_version: 1,
  active: true,
  version: 1,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
};

describe('ProductConfigurationComponent billing policy', () => {
  let fixture: ComponentFixture<ProductConfigurationComponent>;
  const service = {
    getProductPolicyMetadata: vi.fn(() => of(metadata)),
    createProduct: vi.fn(() => of(product)),
    updateProduct: vi.fn(() => of(product)),
    getProduct: vi.fn(() => of(product)),
  };

  beforeEach(async () => {
    Object.values(service).forEach((mock) => mock.mockClear());
    await TestBed.configureTestingModule({
      imports: [ProductConfigurationComponent],
      providers: [
        provideRouter([]),
        { provide: CatalogueAdminService, useValue: service },
      ],
    }).compileComponents();
    vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
    fixture = TestBed.createComponent(ProductConfigurationComponent);
    fixture.detectChanges();
  });

  it('loads server defaults and submits a complete typed billing policy', () => {
    const setInput = (selector: string, value: string) => {
      const input = fixture.nativeElement.querySelector(
        selector,
      ) as HTMLInputElement;
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    setInput('[aria-label="Product slug"]', 'invoice-api');
    setInput('[aria-label="Product name"]', 'Invoice API');
    fixture.detectChanges();

    const form = fixture.nativeElement.querySelector('form') as HTMLFormElement;
    form.dispatchEvent(new Event('submit'));

    expect(service.getProductPolicyMetadata).toHaveBeenCalledOnce();
    expect(service.createProduct).toHaveBeenCalledWith(
      expect.objectContaining({
        slug: 'invoice-api',
        billing_policy: DEFAULT_BILLING_POLICY,
      }),
    );
  });

  it('shows human-readable policy choices with contextual help', () => {
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Require an explicit plan selection');
    expect(text).toContain('Billmesh hosted checkout');
    expect(text).not.toContain('explicit_transition');
    expect(text).not.toContain('provider_hosted');
    expect(text).not.toContain('poll_and_webhook');

    const helpTrigger = fixture.nativeElement.querySelector(
      'button[aria-label="Help for initial plan"]',
    ) as HTMLButtonElement | null;
    expect(helpTrigger).not.toBeNull();
    expect(helpTrigger?.parentElement?.textContent).toContain(
      'Controls how a new customer receives their first plan.',
    );
    expect(helpTrigger?.parentElement?.textContent).toContain(
      'Wait for the application to request a specific plan transition.',
    );
  });

  it('lists create-page entitlements one per row and edits them in a dialog', () => {
    const buttons = Array.from(
      fixture.nativeElement.querySelectorAll('tng-button'),
    ) as HTMLElement[];
    buttons
      .find((button) => button.textContent?.includes('Add entitlement'))
      ?.click();
    fixture.detectChanges();

    const table = fixture.nativeElement.querySelector(
      'billmesh-product-entitlements tng-table',
    ) as HTMLElement | null;
    expect(table).not.toBeNull();
    expect(table?.textContent).toContain('Entitlement');
    expect(table?.textContent).toContain('New entitlement');
    expect(table?.querySelectorAll('tbody tr')).toHaveLength(1);
    const dialog = fixture.nativeElement.querySelector(
      'billmesh-product-entitlements [role="dialog"]',
    ) as HTMLElement | null;
    expect(dialog).not.toBeNull();
    expect(dialog?.textContent).toContain('Create entitlement');
    expect(
      fixture.nativeElement.querySelector('[aria-label="Entitlement key"]'),
    ).not.toBeNull();
  });

  it('uses delegated-access environments as the configuration source of truth', () => {
    expect(fixture.nativeElement.textContent).not.toContain(
      'Configure delegated access for this product',
    );
    expect(fixture.nativeElement.textContent).toContain(
      'No delegated access configured',
    );

    const buttons = Array.from(
      fixture.nativeElement.querySelectorAll('tng-button'),
    ) as HTMLElement[];
    buttons
      .find((button) => button.textContent?.includes('Add environment'))
      ?.click();
    fixture.detectChanges();

    const dialog = fixture.nativeElement.querySelector(
      '[role="dialog"]',
    ) as HTMLElement | null;
    expect(dialog?.textContent).toContain('Add delegated-access environment');
  });
});

describe('ProductConfigurationComponent delegated access editor', () => {
  let fixture: ComponentFixture<ProductConfigurationComponent>;
  const delegatedAccess: readonly ProductDelegationConfiguration[] = [
    {
      product_id: product.id,
      environment: 'development',
      authorizer_client_id: 'daybook-billmesh-authorizer-dev',
      enabled: true,
      version: 1,
      actors: [
        {
          client_id: 'daybook-billmesh-runtime-dev',
          profile: 'runtime',
          actor_type: 'service',
          enabled: true,
        },
      ],
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-02T00:00:00Z',
    },
  ];

  beforeEach(async () => {
    await TestBed.configureTestingModule({
      imports: [ProductConfigurationComponent],
      providers: [
        {
          provide: CatalogueAdminService,
          useValue: {
            getProductPolicyMetadata: vi.fn(() => of(metadata)),
            getProduct: vi.fn(() => of(product)),
            listProductDelegatedAccess: vi.fn(() => of(delegatedAccess)),
            listProductCheckoutConfigurations: vi.fn(() => of([])),
            updateProduct: vi.fn(() => of(product)),
          },
        },
        {
          provide: ActivatedRoute,
          useValue: {
            snapshot: {
              paramMap: { get: () => product.id },
              queryParamMap: { get: () => null },
            },
          },
        },
        {
          provide: Router,
          useValue: {
            navigate: vi.fn(),
            navigateByUrl: vi.fn(),
          },
        },
      ],
    }).compileComponents();

    fixture = TestBed.createComponent(ProductConfigurationComponent);
    fixture.detectChanges();
  });

  it('lists actor clients in a table and applies dialog edits explicitly', () => {
    const table = fixture.nativeElement.querySelector(
      '[aria-label="OAuth actor clients for development"]',
    ) as HTMLElement | null;
    expect(table).not.toBeNull();
    expect(table?.textContent).toContain('daybook-billmesh-runtime-dev');
    expect(table?.querySelectorAll('tbody tr')).toHaveLength(1);

    const editButton = table?.querySelector(
      'button[aria-label="Edit actor client"]',
    ) as HTMLElement | null;
    editButton?.click();
    fixture.detectChanges();

    const dialog = fixture.nativeElement.querySelector(
      '[role="dialog"]',
    ) as HTMLElement | null;
    expect(dialog?.textContent).toContain('Edit OAuth actor client');

    const clientId = dialog?.querySelector(
      '[aria-label="Delegation actor OAuth client ID"]',
    ) as HTMLInputElement;
    clientId.value = 'daybook-billmesh-runtime-v2-dev';
    clientId.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    const applyButton = Array.from(
      dialog?.querySelectorAll('tng-button') ?? [],
    ).find((button) => button.textContent?.includes('Apply changes')) as
      HTMLElement | undefined;
    applyButton?.click();
    fixture.detectChanges();

    expect(table?.textContent).toContain('daybook-billmesh-runtime-v2-dev');
    expect(fixture.nativeElement.querySelector('[role="dialog"]')).toBeNull();
  });
});

describe('ProductConfigurationComponent checkout configuration editor', () => {
  let fixture: ComponentFixture<ProductConfigurationComponent>;
  const checkoutConfiguration: ProductCheckoutConfiguration = {
    product_id: product.id,
    environment: 'development',
    base_url: 'https://api-local.billme.sh',
    return_urls: [
      'https://app-dev.daybook.cloud/app/management/subscription/payment-success',
    ],
    version: 3,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-02T00:00:00Z',
  };
  const savedCheckoutConfiguration: ProductCheckoutConfiguration = {
    ...checkoutConfiguration,
    base_url: 'https://api-dev.billme.sh',
    version: 4,
    updated_at: '2026-01-03T00:00:00Z',
  };
  const service = {
    getProductPolicyMetadata: vi.fn(() => of(metadata)),
    getProduct: vi.fn(() => of(product)),
    listProductDelegatedAccess: vi.fn(() => of([])),
    listProductCheckoutConfigurations: vi.fn(() => of([checkoutConfiguration])),
    putProductCheckoutConfiguration: vi.fn(() =>
      of(savedCheckoutConfiguration),
    ),
    updateProduct: vi.fn(() => of(product)),
  };

  beforeEach(async () => {
    Object.values(service).forEach((mock) => mock.mockClear());
    await TestBed.configureTestingModule({
      imports: [ProductConfigurationComponent],
      providers: [
        { provide: CatalogueAdminService, useValue: service },
        {
          provide: ActivatedRoute,
          useValue: {
            snapshot: {
              paramMap: { get: () => product.id },
              queryParamMap: { get: () => null },
            },
          },
        },
        {
          provide: Router,
          useValue: {
            navigate: vi.fn(),
            navigateByUrl: vi.fn(),
          },
        },
      ],
    }).compileComponents();

    fixture = TestBed.createComponent(ProductConfigurationComponent);
    fixture.detectChanges();
  });

  it('loads and saves a checkout base URL with the complete versioned record', () => {
    const baseUrl = fixture.nativeElement.querySelector(
      '[aria-label="Checkout base URL for development"]',
    ) as HTMLInputElement;
    expect(baseUrl.value).toBe('https://api-local.billme.sh');

    baseUrl.value = 'https://api-dev.billme.sh';
    baseUrl.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    const buttons = Array.from(
      fixture.nativeElement.querySelectorAll('tng-button'),
    ) as HTMLElement[];
    const save = buttons.find((button) =>
      button.textContent?.includes('Save checkout configuration'),
    );
    save?.click();
    fixture.detectChanges();

    expect(service.putProductCheckoutConfiguration).toHaveBeenCalledWith(
      product.id,
      'development',
      {
        environment: 'development',
        base_url: 'https://api-dev.billme.sh',
        return_urls: checkoutConfiguration.return_urls,
        expected_version: 3,
      },
    );
    expect(fixture.nativeElement.textContent).toContain(
      'Checkout configuration saved.',
    );
    expect(fixture.nativeElement.textContent).toContain('v4');
  });

  it('rejects a checkout base URL that contains a path', () => {
    const baseUrl = fixture.nativeElement.querySelector(
      '[aria-label="Checkout base URL for development"]',
    ) as HTMLInputElement;
    baseUrl.value = 'https://api-dev.billme.sh/checkout';
    baseUrl.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    expect(fixture.nativeElement.textContent).toContain(
      'Enter a normalized HTTPS origin with no path, query, fragment, or trailing slash.',
    );
    expect(service.putProductCheckoutConfiguration).not.toHaveBeenCalled();
  });

  it('shows the server conflict when the checkout version is stale', () => {
    service.putProductCheckoutConfiguration.mockReturnValueOnce(
      throwError(
        () =>
          new HttpErrorResponse({
            status: 409,
            error: {
              error: 'checkout configuration changed; reload and retry',
            },
          }),
      ),
    );
    const baseUrl = fixture.nativeElement.querySelector(
      '[aria-label="Checkout base URL for development"]',
    ) as HTMLInputElement;
    baseUrl.value = 'https://api-dev.billme.sh';
    baseUrl.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    const buttons = Array.from(
      fixture.nativeElement.querySelectorAll('tng-button'),
    ) as HTMLElement[];
    buttons
      .find((button) =>
        button.textContent?.includes('Save checkout configuration'),
      )
      ?.click();
    fixture.detectChanges();

    expect(fixture.nativeElement.textContent).toContain(
      'checkout configuration changed; reload and retry',
    );
  });
});
