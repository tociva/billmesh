import { Component, ViewChild, computed, inject, signal } from '@angular/core';
import {
  FormBuilder,
  ReactiveFormsModule,
  Validators,
  type AbstractControl,
  type FormArray,
  type FormControl,
  type FormGroup,
  type ValidationErrors,
} from '@angular/forms';
import { ActivatedRoute, Router } from '@angular/router';
import { CatalogueAdminService } from '@billmesh/api-client';
import type {
  BillingPolicy,
  BillingPolicyMetadata,
  EntitlementSchema,
  Product,
  ProductCheckoutConfiguration,
  ProductDelegationConfiguration,
  ProductDelegationConfigurationInput,
  ProductUpdate,
} from '@billmesh/domain';
import { forkJoin } from 'rxjs';
import {
  TngAccordionComponent,
  TngAccordionItemComponent,
  TngAccordionPanelComponent,
  TngAccordionTriggerComponent,
  TngButtonComponent,
  TngCardComponent,
  TngCheckboxAngularFormsAdapter,
  TngCheckboxComponent,
  TngCopyButtonComponent,
  TngDialogComponent,
  TngEmptyActionsComponent,
  TngEmptyComponent,
  TngEmptyDescriptionComponent,
  TngEmptyIconComponent,
  TngEmptyTitleComponent,
  TngInputAngularFormsAdapter,
  TngInputComponent,
  TngSelectComponent,
  TngStepperComponent,
  TngTable,
  TngTableCellTpl,
  TngTagComponent,
  TngTabsComponent,
  TngTextareaComponent,
  TngToastComponent,
  TngTooltipComponent,
  type TngTableColumn,
} from '@tailng-ui/components';
import { TngIcon } from '@tailng-ui/icons';
import {
  TngTab,
  TngTabList,
  TngTabPanel,
  TngTagIcon,
} from '@tailng-ui/primitives';
import { catalogueMessage, catalogueReturnUrl } from '../../catalogue.helpers';
import { ProductEntitlementsComponent } from '../product-entitlements/product-entitlements.component';

type PolicyOption = Readonly<{
  value: string;
  label: string;
  description: string;
}>;

type DelegationProfile =
  ProductDelegationConfigurationInput['actors'][number]['profile'];
type DelegationActorType =
  ProductDelegationConfigurationInput['actors'][number]['actor_type'];

type DelegationActorForm = FormGroup<{
  clientId: FormControl<string>;
  profile: FormControl<DelegationProfile>;
  actorType: FormControl<DelegationActorType>;
  enabled: FormControl<boolean>;
}>;

type DelegationConfigurationForm = FormGroup<{
  environment: FormControl<string>;
  expectedVersion: FormControl<number>;
  enabled: FormControl<boolean>;
  authorizerClientId: FormControl<string>;
  actors: FormArray<DelegationActorForm>;
}>;

type CheckoutConfigurationForm = FormGroup<{
  environment: FormControl<string>;
  baseUrl: FormControl<string>;
  returnUrls: FormControl<string>;
  version: FormControl<number>;
}>;

type ProductEditorSection =
  'general' | 'checkout' | 'delegated-access' | 'policy' | 'entitlements';

type ProductSaveSection = Exclude<ProductEditorSection, 'checkout'>;

const checkoutAccentPattern = /^#[0-9A-Fa-f]{6}$/;

function checkoutAccentLuminance(value: string): number | null {
  if (!checkoutAccentPattern.test(value)) return null;
  const linear = [1, 3, 5].map((offset) => {
    const channel = Number.parseInt(value.slice(offset, offset + 2), 16) / 255;
    return channel <= 0.03928
      ? channel / 12.92
      : ((channel + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * linear[0] + 0.7152 * linear[1] + 0.0722 * linear[2];
}

function checkoutAccentContrastValidator(
  control: AbstractControl,
): ValidationErrors | null {
  const luminance = checkoutAccentLuminance(String(control.value).trim());
  if (luminance === null) return null;
  return 1.05 / (luminance + 0.05) >= 3
    ? null
    : { checkoutAccentContrast: true };
}

type DelegationActorEditor = Readonly<{
  configuration: DelegationConfigurationForm;
  actorIndex: number | null;
  draft: DelegationActorForm;
}>;

type DelegationConfigurationDraft = FormGroup<{
  environment: FormControl<string>;
  enabled: FormControl<boolean>;
  authorizerClientId: FormControl<string>;
}>;

type DelegationConfigurationEditor = Readonly<{
  configuration: DelegationConfigurationForm | null;
  configurationIndex: number | null;
  draft: DelegationConfigurationDraft;
}>;

type DelegationConfigurationStatus = 'active' | 'disabled' | 'incomplete';

const POLICY_OPTION_COPY: Readonly<
  Record<string, Readonly<{ label: string; description: string }>>
> = {
  identity: {
    label: 'Individual customer',
    description: 'Apply billing separately to each signed-in identity.',
  },
  organization: {
    label: 'Organization',
    description: 'Apply billing to the customer organization as a whole.',
  },
  external_customer: {
    label: 'External customer',
    description:
      'Use a customer identity supplied by the integrating application.',
  },
  retain: {
    label: 'Keep unchanged',
    description: 'Preserve the current owner, access, or entitlement state.',
  },
  reevaluate: {
    label: 'Re-evaluate eligibility',
    description: 'Check eligibility again when ownership changes.',
  },
  unsupported: {
    label: 'Do not allow transfers',
    description: 'Reject ownership transfers for this product.',
  },
  preauthorized_recheck: {
    label: 'Recheck pre-authorized transfer',
    description: 'Allow only pre-authorized transfers that pass a fresh check.',
  },
  reject: {
    label: 'Reject the request',
    description: 'Refuse the operation when the customer is not eligible.',
  },
  require_paid_checkout: {
    label: 'Require paid checkout',
    description: 'Send the customer through paid checkout before continuing.',
  },
  automatic_default: {
    label: 'Assign the default plan automatically',
    description: 'Create the subscription using the configured default plan.',
  },
  explicit_transition: {
    label: 'Require an explicit plan selection',
    description:
      'Wait for the application to request a specific plan transition.',
  },
  restricted: {
    label: 'Create restricted access',
    description:
      'Create the customer with limited access instead of rejecting them.',
  },
  anonymize: {
    label: 'Anonymize billing data',
    description:
      'Remove identifying customer data when the account is deleted.',
  },
  public: {
    label: 'Public access',
    description: 'Allow catalogue access without an application token.',
  },
  application_token: {
    label: 'Application token required',
    description:
      'Require an authorized application token to read the catalogue.',
  },
  expire: {
    label: 'End access when the trial expires',
    description:
      'Do not automatically convert the trial to a paid subscription.',
  },
  require_checkout: {
    label: 'Require checkout to continue',
    description:
      'Ask the customer to complete checkout at the end of the trial.',
  },
  automatic_mandate: {
    label: 'Convert using the saved mandate',
    description:
      'Charge the saved recurring mandate and convert automatically.',
  },
  checkout: {
    label: 'Require checkout',
    description: 'Use checkout for changes between paid plans.',
  },
  mandate_proration: {
    label: 'Prorate using the saved mandate',
    description: 'Apply the paid-plan change and charge the prorated amount.',
  },
  period_end: {
    label: 'At the end of the billing period',
    description: 'Schedule the change for the current billing period end.',
  },
  immediate: {
    label: 'Immediately',
    description: 'Apply the change immediately instead of scheduling it.',
  },
  none: {
    label: 'No automatic refund',
    description: 'Do not issue an automatic refund.',
  },
  prorated: {
    label: 'Prorated refund',
    description: 'Refund the unused portion of the billing period.',
  },
  full: {
    label: 'Full refund',
    description: 'Refund the full eligible charge.',
  },
  resume: {
    label: 'Resume the existing subscription',
    description: 'Restore the existing subscription when possible.',
  },
  new_transition: {
    label: 'Start a new plan transition',
    description: 'Use a new transition to reactivate the subscription.',
  },
  block_new: {
    label: 'Block new usage',
    description: 'Keep current access but prevent additional metered usage.',
  },
  grace_period: {
    label: 'Allow a grace period',
    description: 'Keep access temporarily for the configured grace period.',
  },
  reject_transition: {
    label: 'Reject the plan change',
    description:
      'Prevent the transition while current usage exceeds the new limit.',
  },
  provider_event: {
    label: 'Renew from payment-provider events',
    description:
      'Treat verified payment-provider events as the renewal authority.',
  },
  manual: {
    label: 'Renew manually',
    description: 'Require an explicit renewal action from the application.',
  },
  cancel: {
    label: 'Cancel the subscription',
    description: 'Cancel access when the subscription expires.',
  },
  downgrade_to_default: {
    label: 'Move to the default plan',
    description: 'Downgrade the customer to the configured default plan.',
  },
  revoke: {
    label: 'Revoke access',
    description: 'Remove the related product entitlements.',
  },
  redirect: {
    label: 'Billmesh hosted checkout',
    description: 'Redirect the customer to the Billmesh checkout application.',
  },
  webhook: {
    label: 'Confirm by webhook',
    description: 'Wait for a verified webhook before confirming payment.',
  },
};

const POLICY_FIELD_HELP: Readonly<Record<string, string>> = {
  'customer.scope': 'Defines what owns subscriptions and usage.',
  'customer.ownership_change':
    'Controls what happens when the billing owner changes.',
  'customer.ownership_transfer':
    'Controls whether billing ownership can be transferred.',
  'customer.ineligible_owner_action':
    'Controls what happens when a new owner is not eligible.',
  'onboarding.initial_plan':
    'Controls how a new customer receives their first plan.',
  'onboarding.ineligible_action':
    'Controls onboarding when the customer is not eligible.',
  'onboarding.deletion_retention':
    'Controls billing data retained after account deletion.',
  'catalogue.access': 'Controls who can read the product catalogue.',
  'catalogue.trial_conversion': 'Controls what happens when a trial ends.',
  'lifecycle.paid_to_paid': 'Controls changes from one paid plan to another.',
  'lifecycle.cancellation_default':
    'Sets the default time at which cancellation takes effect.',
  'lifecycle.immediate_cancel_refund':
    'Sets the refund applied to immediate cancellation.',
  'lifecycle.reactivation':
    'Controls how a cancelled subscription is restored.',
  'lifecycle.over_limit':
    'Controls a downgrade when usage exceeds the destination plan.',
  'lifecycle.renewal': 'Defines what event authorizes subscription renewal.',
  'lifecycle.dunning': 'Controls access while payment recovery is in progress.',
  'lifecycle.expiration': 'Controls what happens when a subscription expires.',
  'lifecycle.refund_entitlements': 'Controls product access after a refund.',
  'lifecycle.chargeback_entitlements':
    'Controls product access after a chargeback.',
  'checkout.presentation': 'Controls where the customer completes checkout.',
  'checkout.confirmation':
    'Controls how Billmesh confirms checkout completion.',
};

const POLICY_PATH_OPTION_COPY: Readonly<
  Record<string, Readonly<{ label: string; description: string }>>
> = {
  'customer.ownership_change:retain': {
    label: 'Keep existing eligibility',
    description: 'Keep the current eligibility result when ownership changes.',
  },
  'customer.ownership_transfer:retain': {
    label: 'Transfer without rechecking',
    description:
      'Transfer billing ownership without running another eligibility check.',
  },
  'onboarding.deletion_retention:retain': {
    label: 'Retain billing history',
    description:
      'Keep the billing history after the customer account is deleted.',
  },
  'lifecycle.dunning:none': {
    label: 'No recovery grace period',
    description: 'Do not extend access while attempting to recover payment.',
  },
  'lifecycle.refund_entitlements:retain': {
    label: 'Keep access',
    description: 'Keep product access after a refund.',
  },
  'lifecycle.chargeback_entitlements:retain': {
    label: 'Keep access',
    description: 'Keep product access after a chargeback.',
  },
};

@Component({
  selector: 'billmesh-product-configuration',
  imports: [
    ReactiveFormsModule,
    TngAccordionComponent,
    TngAccordionItemComponent,
    TngAccordionPanelComponent,
    TngAccordionTriggerComponent,
    TngButtonComponent,
    TngCardComponent,
    TngCheckboxAngularFormsAdapter,
    TngCheckboxComponent,
    TngCopyButtonComponent,
    TngDialogComponent,
    TngEmptyActionsComponent,
    TngEmptyComponent,
    TngEmptyDescriptionComponent,
    TngEmptyIconComponent,
    TngEmptyTitleComponent,
    TngIcon,
    TngInputAngularFormsAdapter,
    TngInputComponent,
    TngSelectComponent,
    TngStepperComponent,
    TngTable,
    TngTableCellTpl,
    TngTab,
    TngTabList,
    TngTabPanel,
    TngTagComponent,
    TngTagIcon,
    TngTabsComponent,
    TngTextareaComponent,
    TngToastComponent,
    TngTooltipComponent,
    ProductEntitlementsComponent,
  ],
  templateUrl: './product-configuration.component.html',
  styleUrl: '../../catalogue.shared.css',
})
export class ProductConfigurationComponent {
  @ViewChild(ProductEntitlementsComponent)
  private productEntitlements?: ProductEntitlementsComponent;
  @ViewChild('productToast')
  private productToast?: TngToastComponent;
  private readonly catalogue = inject(CatalogueAdminService);
  private readonly formBuilder = inject(FormBuilder);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);

  protected readonly productId = this.route.snapshot.paramMap.get('productId');
  protected readonly editMode = this.productId !== null;
  protected readonly loading = signal(this.editMode);
  protected readonly saving = signal(false);
  protected readonly savingSection = signal<ProductSaveSection | null>(null);
  protected readonly error = signal('');
  protected readonly sectionError = signal('');
  protected readonly checkoutConfigurationError = signal('');
  protected readonly savedCheckoutEnvironment = signal('');
  protected readonly savingCheckoutEnvironment = signal<string | null>(null);
  protected readonly creatingCheckoutConfiguration =
    signal<CheckoutConfigurationForm | null>(null);
  protected readonly activeSection = signal<ProductEditorSection>('general');
  protected readonly product = signal<Product | null>(null);
  protected readonly policyMetadata = signal<BillingPolicyMetadata | null>(
    null,
  );
  protected readonly emptySchema: EntitlementSchema = { fields: [] };
  protected readonly editingDelegationActor =
    signal<DelegationActorEditor | null>(null);
  protected readonly editingDelegationConfiguration =
    signal<DelegationConfigurationEditor | null>(null);
  protected readonly delegationActorColumns: readonly TngTableColumn<DelegationActorForm>[] =
    [
      { id: 'clientId', label: 'Actor client ID', width: '24rem' },
      { id: 'profile', label: 'Billmesh profile', width: '11rem' },
      { id: 'actorType', label: 'Actor type', width: '9rem' },
      { id: 'scope', label: 'Derived scope', width: '14rem' },
      { id: 'status', label: 'Status', width: '8rem' },
      {
        id: 'actions',
        label: 'Actions',
        align: 'end',
        headerAlign: 'end',
        width: '6rem',
      },
    ];
  protected readonly title = computed(() =>
    this.editMode ? 'Edit product' : 'Create product',
  );

  protected selectSection(value: unknown): void {
    if (
      value === 'general' ||
      value === 'checkout' ||
      value === 'delegated-access' ||
      value === 'policy' ||
      value === 'entitlements'
    ) {
      this.sectionError.set('');
      this.activeSection.set(value);
    }
  }

  protected sectionDirty(section: ProductSaveSection): boolean {
    switch (section) {
      case 'general':
        return (
          this.form.controls.name.dirty ||
          this.form.controls.description.dirty ||
          this.form.controls.checkoutBranding.dirty
        );
      case 'delegated-access':
        return this.form.controls.delegatedAccess.dirty;
      case 'policy':
        return this.form.controls.policy.dirty;
      case 'entitlements':
        return Boolean(this.productEntitlements?.dirty);
    }
  }

  protected saveSection(section: ProductSaveSection): void {
    const product = this.product();
    if (!product || this.savingSection() !== null) return;

    let input: ProductUpdate | null = null;
    switch (section) {
      case 'general': {
        this.form.controls.name.markAsTouched();
        this.form.controls.description.markAsTouched();
        this.form.controls.checkoutBranding.markAllAsTouched();
        if (
          this.form.controls.name.invalid ||
          this.form.controls.description.invalid ||
          this.form.controls.checkoutBranding.invalid
        ) {
          this.sectionError.set(
            'Correct the highlighted product and branding fields before saving.',
          );
          return;
        }
        const value = this.form.getRawValue();
        input = {
          version: product.version,
          name: value.name.trim(),
          description: value.description.trim(),
          checkout_branding: {
            display_name:
              value.checkoutBranding.displayName.trim() || value.name.trim(),
            logo_url: value.checkoutBranding.logoUrl.trim() || null,
            accent_color: value.checkoutBranding.accentColor
              .trim()
              .toUpperCase(),
          },
        };
        break;
      }
      case 'delegated-access':
        this.form.controls.delegatedAccess.markAllAsTouched();
        if (
          this.form.controls.delegatedAccess.invalid ||
          this.delegationValidationError()
        ) {
          this.sectionError.set(
            this.delegationValidationError() ||
              'Correct the delegated-access configuration before saving.',
          );
          return;
        }
        input = {
          version: product.version,
          delegated_access: this.delegatedAccessInputs(),
        };
        break;
      case 'policy':
        this.form.controls.policy.markAllAsTouched();
        if (this.form.controls.policy.invalid || this.policyValidationError()) {
          this.sectionError.set(
            this.policyValidationError() ||
              'Correct the billing policy before saving.',
          );
          return;
        }
        input = {
          version: product.version,
          billing_policy: this.billingPolicy(),
        };
        break;
      case 'entitlements':
        this.productEntitlements?.markAllAsTouched();
        if (!this.productEntitlements?.valid) {
          this.sectionError.set(
            'Correct the entitlement schema before saving.',
          );
          return;
        }
        input = {
          version: product.version,
          entitlement_schema: this.productEntitlements.value(),
        };
        break;
    }

    if (!input) return;

    this.savingSection.set(section);
    this.sectionError.set('');
    this.catalogue.updateProduct(product.id, input).subscribe({
      next: (saved) => {
        this.product.set(saved);
        this.markSectionPristine(section);
        this.savingSection.set(null);
        this.productToast?.show('Your changes were saved.', {
          title: this.sectionLabel(section),
          tone: 'success',
        });
      },
      error: (error: unknown) => {
        this.sectionError.set(catalogueMessage(error));
        this.savingSection.set(null);
      },
    });
  }
  protected readonly checkoutConfigurations =
    this.formBuilder.array<CheckoutConfigurationForm>([]);
  protected readonly form = this.formBuilder.nonNullable.group({
    slug: [
      '',
      [
        Validators.required,
        Validators.minLength(2),
        Validators.maxLength(63),
        Validators.pattern(/^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$/),
      ],
    ],
    name: ['', [Validators.required, Validators.maxLength(120)]],
    description: ['', [Validators.maxLength(2000)]],
    checkoutBranding: this.formBuilder.nonNullable.group({
      displayName: ['', [Validators.maxLength(80)]],
      logoUrl: [
        '',
        [Validators.maxLength(2048), Validators.pattern(/^https:\/\/[^\s]+$/)],
      ],
      accentColor: [
        '#3157D5',
        [
          Validators.required,
          Validators.pattern(checkoutAccentPattern),
          checkoutAccentContrastValidator,
        ],
      ],
    }),
    delegatedAccess: this.formBuilder.nonNullable.group({
      configurations: this.formBuilder.array<DelegationConfigurationForm>([]),
    }),
    policy: this.formBuilder.nonNullable.group({
      customerScope: ['identity'],
      freeAllowance: [
        1,
        [Validators.required, Validators.min(0), Validators.max(1_000_000)],
      ],
      ownershipChange: ['retain'],
      ownershipTransfer: ['unsupported'],
      ineligibleOwnerAction: ['require_paid_checkout'],
      allowWithoutSubscription: [true],
      initialPlan: ['explicit_transition'],
      onboardingIneligibleAction: ['require_paid_checkout'],
      deletionRetention: ['retain'],
      catalogueAccess: ['application_token'],
      catalogueRequired: [false],
      presentationFields: ['description, price, entitlements, availability'],
      trialEnabled: [false],
      trialDays: [
        0,
        [Validators.required, Validators.min(0), Validators.max(3650)],
      ],
      trialConversion: ['expire'],
      paidToPaid: ['checkout'],
      cancellationDefault: ['period_end'],
      allowImmediateCancel: [true],
      immediateCancelRefund: ['none'],
      allowCancellationWithdraw: [false],
      reactivation: ['new_transition'],
      overLimit: ['block_new'],
      renewal: ['provider_event'],
      gracePeriodDays: [
        3,
        [Validators.required, Validators.min(0), Validators.max(365)],
      ],
      dunning: ['grace_period'],
      expiration: ['cancel'],
      refundEntitlements: ['revoke'],
      chargebackEntitlements: ['revoke'],
      freshSeconds: [
        300,
        [Validators.required, Validators.min(0), Validators.max(2_592_000)],
      ],
      degradedSeconds: [
        0,
        [Validators.required, Validators.min(0), Validators.max(2_592_000)],
      ],
      failClosedOperations: [
        'subscription_change, credit_purchase, limit_increase',
      ],
      refreshSeconds: [
        60,
        [Validators.required, Validators.min(1), Validators.max(2_592_000)],
      ],
      reconciliationSeconds: [
        300,
        [Validators.required, Validators.min(1), Validators.max(2_592_000)],
      ],
      redirectOrigins: [''],
      checkoutPresentation: ['redirect'],
      recurringMandate: [false],
      confirmation: ['webhook'],
    }),
  });

  constructor() {
    this.loading.set(true);
    this.catalogue.getProductPolicyMetadata().subscribe({
      next: (metadata) => {
        this.policyMetadata.set(metadata);
        this.setPolicy(metadata.defaults);
        if (this.productId) this.loadProduct(this.productId);
        else this.loading.set(false);
      },
      error: (error: unknown) => {
        this.error.set(catalogueMessage(error));
        this.loading.set(false);
      },
    });
  }

  protected submit(): void {
    if (
      this.form.invalid ||
      !this.productEntitlements?.valid ||
      Boolean(this.policyValidationError()) ||
      Boolean(this.delegationValidationError())
    ) {
      this.form.markAllAsTouched();
      this.productEntitlements?.markAllAsTouched();
      return;
    }
    this.saving.set(true);
    this.error.set('');
    const value = this.form.getRawValue();
    const checkoutBranding = {
      display_name:
        value.checkoutBranding.displayName.trim() || value.name.trim(),
      logo_url: value.checkoutBranding.logoUrl.trim() || null,
      accent_color: value.checkoutBranding.accentColor.trim().toUpperCase(),
    };
    const delegationConfigurations =
      this.form.controls.delegatedAccess.controls.configurations;
    const delegatedAccess =
      delegationConfigurations.length > 0 &&
      (!this.editMode || delegationConfigurations.dirty)
        ? this.delegatedAccessInputs()
        : undefined;
    const request = this.productId
      ? this.catalogue.updateProduct(this.productId, {
          version: this.product()!.version,
          name: value.name.trim(),
          description: value.description.trim(),
          checkout_branding: checkoutBranding,
          entitlement_schema: this.productEntitlements.value(),
          billing_policy: this.billingPolicy(),
          ...(delegatedAccess ? { delegated_access: delegatedAccess } : {}),
        })
      : this.catalogue.createProduct({
          slug: value.slug.trim(),
          name: value.name.trim(),
          description: value.description.trim(),
          checkout_branding: checkoutBranding,
          entitlement_schema: this.productEntitlements.value(),
          billing_policy: this.billingPolicy(),
          ...(delegatedAccess ? { delegated_access: delegatedAccess } : {}),
        });
    request.subscribe({
      next: (product) => {
        this.saving.set(false);
        void this.router.navigate(['/app/catalogue', product.id], {
          queryParams: { burl: this.returnUrl() },
        });
      },
      error: (error: unknown) => {
        this.error.set(catalogueMessage(error));
        this.saving.set(false);
      },
    });
  }

  protected canSave(): boolean {
    return (
      !this.saving() &&
      this.form.valid &&
      Boolean(this.productEntitlements?.valid) &&
      !this.policyValidationError() &&
      !this.delegationValidationError()
    );
  }

  protected checkoutAccentForeground(value: string): string {
    const luminance = checkoutAccentLuminance(value);
    return luminance !== null && luminance > 0.179 ? '#111827' : '#FFFFFF';
  }

  protected saveCheckoutConfiguration(
    configuration: CheckoutConfigurationForm,
  ): void {
    const productId = this.productId;
    const validationError =
      this.checkoutConfigurationValidationError(configuration);
    if (!productId || validationError) {
      configuration.markAllAsTouched();
      return;
    }

    const value = configuration.getRawValue();
    const environment = value.environment.trim();
    this.savingCheckoutEnvironment.set(environment);
    this.checkoutConfigurationError.set('');
    this.savedCheckoutEnvironment.set('');
    this.catalogue
      .putProductCheckoutConfiguration(productId, environment, {
        environment,
        base_url: value.baseUrl.trim(),
        return_urls: this.textLines(value.returnUrls),
        expected_version: value.version,
      })
      .subscribe({
        next: (saved) => {
          configuration.setValue({
            environment: saved.environment,
            baseUrl: saved.base_url,
            returnUrls: saved.return_urls.join('\n'),
            version: saved.version,
          });
          configuration.markAsPristine();
          this.savedCheckoutEnvironment.set(saved.environment);
          this.savingCheckoutEnvironment.set(null);
        },
        error: (error: unknown) => {
          this.checkoutConfigurationError.set(catalogueMessage(error));
          this.savingCheckoutEnvironment.set(null);
        },
      });
  }

  protected addCheckoutConfiguration(): void {
    const configuration = this.createCheckoutConfigurationGroup();
    const existingEnvironments = new Set(
      this.checkoutConfigurations.controls.map(
        (item) => item.controls.environment.value,
      ),
    );
    const suggestedEnvironment = ['development', 'production'].find(
      (environment) => !existingEnvironments.has(environment),
    );
    configuration.controls.environment.setValue(suggestedEnvironment ?? '');
    this.checkoutConfigurationError.set('');
    this.creatingCheckoutConfiguration.set(configuration);
  }

  protected closeCheckoutConfigurationEditor(): void {
    this.creatingCheckoutConfiguration.set(null);
  }

  protected onCheckoutConfigurationEditorOpenChange(open: boolean): void {
    if (!open) this.closeCheckoutConfigurationEditor();
  }

  protected saveNewCheckoutConfiguration(): void {
    const productId = this.productId;
    const configuration = this.creatingCheckoutConfiguration();
    if (!productId || !configuration) return;

    configuration.markAllAsTouched();
    const value = configuration.getRawValue();
    const environment = value.environment.trim();
    const duplicateEnvironment = this.checkoutConfigurations.controls.some(
      (item) => item.controls.environment.value === environment,
    );
    const validationError = duplicateEnvironment
      ? `Checkout environment ${environment || 'identifier'} already exists.`
      : this.checkoutConfigurationValidationError(configuration);
    if (validationError) {
      this.checkoutConfigurationError.set(validationError);
      return;
    }

    this.savingCheckoutEnvironment.set(environment);
    this.checkoutConfigurationError.set('');
    this.catalogue
      .putProductCheckoutConfiguration(productId, environment, {
        environment,
        base_url: value.baseUrl.trim(),
        return_urls: this.textLines(value.returnUrls),
        expected_version: 0,
      })
      .subscribe({
        next: (saved) => {
          this.checkoutConfigurations.push(
            this.createCheckoutConfigurationGroup(saved),
          );
          this.savedCheckoutEnvironment.set(saved.environment);
          this.savingCheckoutEnvironment.set(null);
          this.creatingCheckoutConfiguration.set(null);
          this.productToast?.show('Checkout environment created.', {
            title: this.delegationLabel(saved.environment),
            tone: 'success',
          });
        },
        error: (error: unknown) => {
          this.checkoutConfigurationError.set(catalogueMessage(error));
          this.savingCheckoutEnvironment.set(null);
        },
      });
  }

  protected checkoutConfigurationValidationError(
    configuration: CheckoutConfigurationForm,
  ): string {
    const value = configuration.getRawValue();
    const environment = value.environment.trim();
    if (!/^[a-z][a-z0-9-]{0,62}$/.test(environment)) {
      return 'Environment must use lowercase letters, numbers, and hyphens.';
    }
    const baseUrl = value.baseUrl.trim();
    try {
      const parsed = new URL(baseUrl);
      const loopback =
        parsed.hostname === 'localhost' ||
        parsed.hostname === '127.0.0.1' ||
        parsed.hostname === '[::1]';
      if (
        (parsed.protocol !== 'https:' &&
          !(parsed.protocol === 'http:' && loopback)) ||
        parsed.origin !== baseUrl ||
        parsed.username ||
        parsed.password ||
        parsed.search ||
        parsed.hash
      ) {
        return 'Enter a normalized HTTPS origin with no path, query, fragment, or trailing slash.';
      }
    } catch {
      return 'Enter a valid checkout base URL.';
    }

    const returnUrls = this.textLines(value.returnUrls);
    if (!returnUrls.length) return 'Enter at least one return URL.';
    if (new Set(returnUrls).size !== returnUrls.length) {
      return 'Return URLs must be unique.';
    }
    return '';
  }

  protected setupSteps() {
    return [
      {
        value: 'delegated-access',
        label: 'Delegated access',
        description: 'IdNest OAuth client mapping',
        completed: !this.delegationValidationError(),
      },
      {
        value: 'details',
        label: 'Product details',
        description: 'Slug, name & description',
        completed:
          this.form.controls.slug.valid &&
          this.form.controls.name.valid &&
          this.form.controls.description.valid &&
          this.form.controls.checkoutBranding.valid,
      },
      {
        value: 'policy',
        label: 'Billing policy',
        description: 'Eligibility, lifecycle & checkout',
        completed:
          this.form.controls.policy.valid && !this.policyValidationError(),
      },
      {
        value: 'entitlements',
        label: 'Entitlements',
        description: 'Product access & limits',
        completed: Boolean(this.productEntitlements?.valid),
      },
    ] as const;
  }

  protected activeSetupStep(): string {
    return (
      this.setupSteps().find((step) => !step.completed)?.value ?? 'entitlements'
    );
  }

  protected updateSelect<T extends string>(
    control: FormControl<T>,
    value: unknown,
  ): void {
    if (typeof value !== 'string') return;
    control.setValue(value as T);
    control.markAsDirty();
  }

  protected updateText(
    control: FormControl<string>,
    value: string | null,
  ): void {
    control.setValue(value ?? '');
    control.markAsDirty();
  }

  protected updateNumber(
    control: FormControl<number>,
    value: string | null,
  ): void {
    const parsed = value === null || value.trim() === '' ? NaN : Number(value);
    control.setValue(
      Number.isFinite(parsed) ? parsed : (null as unknown as number),
    );
    control.markAsDirty();
  }

  protected numberInputValue(value: number | null): string {
    return value?.toString() ?? '';
  }

  protected back(): void {
    void this.router.navigateByUrl(
      this.editMode && this.productId
        ? `/app/catalogue/${encodeURIComponent(this.productId)}?burl=${encodeURIComponent(this.returnUrl())}`
        : this.returnUrl(),
    );
  }

  private loadProduct(id: string): void {
    forkJoin({
      product: this.catalogue.getProduct(id),
      delegatedAccess: this.catalogue.listProductDelegatedAccess(id),
      checkoutConfigurations:
        this.catalogue.listProductCheckoutConfigurations(id),
    }).subscribe({
      next: ({ product, delegatedAccess, checkoutConfigurations }) => {
        this.product.set(product);
        this.form.reset({
          slug: product.slug,
          name: product.name,
          description: product.description,
          checkoutBranding: {
            displayName: product.checkout_branding.display_name,
            logoUrl: product.checkout_branding.logo_url ?? '',
            accentColor: product.checkout_branding.accent_color,
          },
        });
        this.setPolicy(product.billing_policy);
        this.form.controls.slug.disable();
        const delegationForms =
          this.form.controls.delegatedAccess.controls.configurations;
        delegationForms.clear();
        for (const configuration of delegatedAccess) {
          delegationForms.push(
            this.createDelegationConfigurationGroup(configuration),
          );
        }
        this.checkoutConfigurations.clear();
        for (const configuration of checkoutConfigurations) {
          this.checkoutConfigurations.push(
            this.createCheckoutConfigurationGroup(configuration),
          );
        }
        this.loading.set(false);
      },
      error: (error: unknown) => {
        this.error.set(catalogueMessage(error));
        this.loading.set(false);
      },
    });
  }

  protected options(path: string): readonly PolicyOption[] {
    return (this.policyMetadata()?.options[path] ?? []).map((value) => {
      const copy = this.optionCopy(path, value);
      return {
        value,
        label: copy?.label ?? this.humanize(value),
        description:
          copy?.description ?? `Use ${this.humanize(value).toLowerCase()}.`,
      };
    });
  }

  protected policyOptionLabel(value: string, path = ''): string {
    return this.optionCopy(path, value)?.label ?? this.humanize(value);
  }

  protected policyHelp(path: string, value: string): string {
    const field = POLICY_FIELD_HELP[path] ?? 'Controls this billing behavior.';
    const option = this.optionCopy(path, value)?.description;
    return option ? `${field} Current choice: ${option}` : field;
  }

  protected policyValidationError(): string {
    const value = this.form.controls.policy.getRawValue();
    if (value.trialEnabled !== value.trialDays > 0) {
      return 'Trial days must be positive only when trials are enabled.';
    }
    if (value.dunning === 'grace_period' && value.gracePeriodDays === 0) {
      return 'Grace-period dunning requires a positive grace period.';
    }
    if (
      value.cancellationDefault === 'immediate' &&
      !value.allowImmediateCancel
    ) {
      return 'Immediate cancellation cannot be the default while it is disabled.';
    }
    if (
      value.recurringMandate &&
      value.paidToPaid !== 'mandate_proration' &&
      value.trialConversion !== 'automatic_mandate'
    ) {
      return 'Recurring mandates require mandate proration or automatic trial conversion.';
    }
    if (
      (value.paidToPaid === 'mandate_proration' ||
        value.trialConversion === 'automatic_mandate') &&
      !value.recurringMandate
    ) {
      return 'Mandate-based behavior requires recurring mandates.';
    }
    if (
      value.degradedSeconds > 0 &&
      value.degradedSeconds < value.freshSeconds
    ) {
      return 'Degraded-mode age cannot be shorter than fresh snapshot age.';
    }
    const origins = this.lines(value.redirectOrigins);
    if (new Set(origins).size !== origins.length) {
      return 'Checkout redirect origins must be unique.';
    }
    for (const origin of origins) {
      try {
        const parsed = new URL(origin);
        if (
          (parsed.protocol !== 'https:' &&
            !(
              parsed.protocol === 'http:' &&
              (parsed.hostname === 'localhost' ||
                parsed.hostname === '127.0.0.1')
            )) ||
          parsed.pathname !== '/' ||
          parsed.search ||
          parsed.hash ||
          parsed.username ||
          parsed.password
        ) {
          return `Checkout redirect origin ${origin} is invalid.`;
        }
      } catch {
        return `Checkout redirect origin ${origin} is invalid.`;
      }
    }
    return '';
  }

  protected delegationValidationError(): string {
    const value = this.form.controls.delegatedAccess.getRawValue();
    const environments = new Set<string>();
    for (const configuration of value.configurations) {
      const environment = configuration.environment.trim();
      if (!/^[a-z][a-z0-9-]{0,62}$/.test(environment)) {
        return 'Each delegated-access environment must be lowercase and hyphenated.';
      }
      if (environments.has(environment)) {
        return 'Delegated-access environments must be unique.';
      }
      environments.add(environment);
      const authorizer = configuration.authorizerClientId.trim();
      if (!authorizer || authorizer.length > 255) {
        return 'Each environment requires a valid grant authorizer client ID.';
      }
      const actorIds = new Set<string>();
      let enabledActors = 0;
      for (const actor of configuration.actors) {
        const clientId = actor.clientId.trim();
        if (!clientId || clientId.length > 255) {
          return 'Every actor requires a valid OAuth client ID.';
        }
        if (clientId === authorizer) {
          return 'The grant authorizer client cannot also be an actor.';
        }
        if (actorIds.has(clientId)) {
          return 'Actor client IDs must be unique within an environment.';
        }
        actorIds.add(clientId);
        if (
          (actor.profile === 'catalogue' || actor.profile === 'runtime') &&
          actor.actorType !== 'service'
        ) {
          return `${actor.profile} actors must use the service actor type.`;
        }
        if (
          actor.profile !== 'catalogue' &&
          actor.profile !== 'billing' &&
          actor.profile !== 'runtime'
        ) {
          return 'Actor profile must be catalogue, billing, or runtime.';
        }
        if (actor.enabled) enabledActors += 1;
      }
      if (configuration.enabled && enabledActors === 0) {
        return 'Every enabled environment requires at least one enabled actor.';
      }
    }
    return '';
  }

  protected addDelegationConfiguration(): void {
    this.editingDelegationConfiguration.set({
      configuration: null,
      configurationIndex: null,
      draft: this.createDelegationConfigurationDraft(),
    });
  }

  protected editDelegationConfiguration(
    configuration: DelegationConfigurationForm,
    configurationIndex: number,
  ): void {
    this.editingDelegationConfiguration.set({
      configuration,
      configurationIndex,
      draft: this.createDelegationConfigurationDraft(configuration),
    });
  }

  protected applyDelegationConfiguration(): void {
    const editor = this.editingDelegationConfiguration();
    if (!editor || this.delegationConfigurationEditorValidationError()) return;
    const value = editor.draft.getRawValue();
    if (editor.configuration) {
      editor.configuration.controls.environment.setValue(
        value.environment.trim(),
      );
      editor.configuration.controls.authorizerClientId.setValue(
        value.authorizerClientId.trim(),
      );
      editor.configuration.controls.enabled.setValue(value.enabled);
      editor.configuration.markAsDirty();
    } else {
      const configurations =
        this.form.controls.delegatedAccess.controls.configurations;
      configurations.push(
        this.createDelegationConfigurationGroup({
          environment: value.environment.trim(),
          expected_version: 0,
          enabled: value.enabled,
          authorizer_client_id: value.authorizerClientId.trim(),
          actors: [],
        }),
      );
      configurations.markAsDirty();
    }
    this.closeDelegationConfigurationEditor();
  }

  protected closeDelegationConfigurationEditor(): void {
    this.editingDelegationConfiguration.set(null);
  }

  protected onDelegationConfigurationEditorOpenChange(open: boolean): void {
    if (!open) this.closeDelegationConfigurationEditor();
  }

  protected delegationConfigurationEditorTitle(): string {
    return this.editingDelegationConfiguration()?.configuration
      ? 'Edit delegated-access environment'
      : 'Add delegated-access environment';
  }

  protected delegationConfigurationEditorValidationError(): string {
    const editor = this.editingDelegationConfiguration();
    if (!editor) return '';
    const value = editor.draft.getRawValue();
    const environment = value.environment.trim();
    if (!/^[a-z][a-z0-9-]{0,62}$/.test(environment)) {
      return 'Environment must be lowercase and may contain hyphens.';
    }
    const duplicateEnvironment =
      this.form.controls.delegatedAccess.controls.configurations.controls.some(
        (configuration, index) =>
          index !== editor.configurationIndex &&
          configuration.controls.environment.value.trim() === environment,
      );
    if (duplicateEnvironment) return 'Environment must be unique.';
    const authorizerClientId = value.authorizerClientId.trim();
    if (!authorizerClientId || authorizerClientId.length > 255) {
      return 'Enter a grant authorizer client ID of 255 characters or fewer.';
    }
    if (
      editor.configuration?.controls.actors.controls.some(
        (actor) => actor.controls.clientId.value.trim() === authorizerClientId,
      )
    ) {
      return 'The grant authorizer client cannot also be an actor.';
    }
    return '';
  }

  protected removeDelegationConfiguration(index: number): void {
    const configurations =
      this.form.controls.delegatedAccess.controls.configurations;
    const configuration = configurations.at(index);
    if (configuration.controls.expectedVersion.value > 0) {
      configuration.controls.enabled.setValue(false);
      configuration.markAsDirty();
      return;
    }
    configurations.removeAt(index);
    configurations.markAsDirty();
  }

  protected addDelegationActor(
    configuration: DelegationConfigurationForm,
  ): void {
    this.editingDelegationActor.set({
      configuration,
      actorIndex: null,
      draft: this.createDelegationActorGroup(),
    });
  }

  protected editDelegationActor(
    configuration: DelegationConfigurationForm,
    actorIndex: number,
  ): void {
    const value = configuration.controls.actors.at(actorIndex).getRawValue();
    this.editingDelegationActor.set({
      configuration,
      actorIndex,
      draft: this.createDelegationActorGroup({
        client_id: value.clientId,
        profile: value.profile,
        actor_type: value.actorType,
        enabled: value.enabled,
      }),
    });
  }

  protected applyDelegationActor(): void {
    const editor = this.editingDelegationActor();
    if (!editor || this.delegationActorEditorValidationError()) return;
    const value = editor.draft.getRawValue();
    if (editor.actorIndex === null) {
      editor.configuration.controls.actors.push(
        this.createDelegationActorGroup({
          client_id: value.clientId.trim(),
          profile: value.profile,
          actor_type: value.actorType,
          enabled: value.enabled,
        }),
      );
    } else {
      const actor = editor.configuration.controls.actors.at(editor.actorIndex);
      actor.setValue({
        clientId: value.clientId.trim(),
        profile: value.profile,
        actorType: value.actorType,
        enabled: value.enabled,
      });
      actor.markAsDirty();
    }
    editor.configuration.controls.actors.markAsDirty();
    editor.configuration.markAsDirty();
    this.closeDelegationActorEditor();
  }

  protected closeDelegationActorEditor(): void {
    this.editingDelegationActor.set(null);
  }

  protected onDelegationActorEditorOpenChange(open: boolean): void {
    if (!open) this.closeDelegationActorEditor();
  }

  protected delegationActorEditorTitle(): string {
    return this.editingDelegationActor()?.actorIndex === null
      ? 'Add OAuth actor client'
      : 'Edit OAuth actor client';
  }

  protected delegationActorEditorValidationError(): string {
    const editor = this.editingDelegationActor();
    if (!editor) return '';
    const value = editor.draft.getRawValue();
    const clientId = value.clientId.trim();
    if (!clientId || clientId.length > 255) {
      return 'Enter an actor client ID of 255 characters or fewer.';
    }
    if (
      clientId === editor.configuration.controls.authorizerClientId.value.trim()
    ) {
      return 'The grant authorizer client cannot also be an actor.';
    }
    const duplicateActor = editor.configuration.controls.actors.controls.some(
      (actor, index) =>
        index !== editor.actorIndex &&
        actor.controls.clientId.value.trim() === clientId,
    );
    if (duplicateActor) {
      return 'Actor client IDs must be unique within an environment.';
    }
    if (
      (value.profile === 'catalogue' || value.profile === 'runtime') &&
      value.actorType !== 'service'
    ) {
      return `${this.delegationLabel(value.profile)} actors must use the service actor type.`;
    }
    return '';
  }

  protected removeDelegationActor(
    configuration: DelegationConfigurationForm,
    index: number,
  ): void {
    configuration.controls.actors.removeAt(index);
    configuration.controls.actors.markAsDirty();
  }

  protected updateDelegationProfile(
    actor: DelegationActorForm,
    value: unknown,
  ): void {
    if (value !== 'catalogue' && value !== 'billing' && value !== 'runtime') {
      return;
    }
    actor.controls.profile.setValue(value);
    if (value !== 'billing') actor.controls.actorType.setValue('service');
    actor.markAsDirty();
  }

  protected delegationActorRows(
    configuration: DelegationConfigurationForm,
  ): readonly DelegationActorForm[] {
    return configuration.controls.actors.controls;
  }

  protected delegationExpandedEnvironments(): readonly string[] {
    const configurations =
      this.form.controls.delegatedAccess.controls.configurations.controls;
    const incomplete = configurations
      .filter(
        (configuration) =>
          this.delegationConfigurationStatus(configuration) === 'incomplete',
      )
      .map((configuration) => configuration.controls.environment.value.trim());
    if (incomplete.length) return incomplete;
    const first = configurations[0]?.controls.environment.value.trim();
    return first ? [first] : [];
  }

  protected delegationConfigurationStatus(
    configuration: DelegationConfigurationForm,
  ): DelegationConfigurationStatus {
    if (this.delegationConfigurationIsIncomplete(configuration)) {
      return 'incomplete';
    }
    return configuration.controls.enabled.value ? 'active' : 'disabled';
  }

  protected delegationConfigurationStatusLabel(
    configuration: DelegationConfigurationForm,
  ): string {
    return this.delegationLabel(
      this.delegationConfigurationStatus(configuration),
    );
  }

  protected delegationConfigurationStatusTone(
    configuration: DelegationConfigurationForm,
  ): 'neutral' | 'success' | 'warning' {
    const status = this.delegationConfigurationStatus(configuration);
    if (status === 'active') return 'success';
    if (status === 'incomplete') return 'warning';
    return 'neutral';
  }

  protected enabledDelegationActorCount(
    configuration: DelegationConfigurationForm,
  ): number {
    return configuration.controls.actors.controls.filter(
      (actor) => actor.controls.enabled.value,
    ).length;
  }

  protected delegationActorSummary(
    configuration: DelegationConfigurationForm,
  ): string {
    const total = configuration.controls.actors.length;
    const enabled = this.enabledDelegationActorCount(configuration);
    const actorLabel = total === 1 ? 'actor' : 'actors';
    return `${total} ${actorLabel} · ${enabled} active`;
  }

  protected delegationScope(profile: DelegationProfile): string {
    return `billmesh.${profile}`;
  }

  protected delegationLabel(value: string): string {
    return value
      .split(/[-_]/)
      .filter(Boolean)
      .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
      .join(' ');
  }

  private delegationConfigurationIsIncomplete(
    configuration: DelegationConfigurationForm,
  ): boolean {
    const value = configuration.getRawValue();
    const environment = value.environment.trim();
    const environmentCount =
      this.form.controls.delegatedAccess.controls.configurations.controls.filter(
        (candidate) =>
          candidate.controls.environment.value.trim() === environment,
      ).length;
    if (!/^[a-z][a-z0-9-]{0,62}$/.test(environment) || environmentCount > 1) {
      return true;
    }
    const authorizer = value.authorizerClientId.trim();
    if (!authorizer || authorizer.length > 255) return true;
    const actorIds = new Set<string>();
    let enabledActors = 0;
    for (const actor of value.actors) {
      const clientId = actor.clientId.trim();
      if (
        !clientId ||
        clientId.length > 255 ||
        clientId === authorizer ||
        actorIds.has(clientId) ||
        ((actor.profile === 'catalogue' || actor.profile === 'runtime') &&
          actor.actorType !== 'service')
      ) {
        return true;
      }
      actorIds.add(clientId);
      if (actor.enabled) enabledActors += 1;
    }
    return value.enabled && enabledActors === 0;
  }

  protected readonly delegationProfileOptions = [
    { value: 'catalogue', label: 'Catalogue' },
    { value: 'billing', label: 'Billing' },
    { value: 'runtime', label: 'Runtime' },
  ];

  protected delegationActorTypeOptions(profile: string) {
    return profile === 'billing'
      ? [
          { value: 'user', label: 'User' },
          { value: 'service', label: 'Service' },
        ]
      : [{ value: 'service', label: 'Service' }];
  }

  private delegatedAccessInputs(): ProductDelegationConfigurationInput[] {
    return this.form.controls.delegatedAccess.controls.configurations.controls.map(
      (configuration) => {
        const value = configuration.getRawValue();
        return {
          environment: value.environment.trim(),
          expected_version: value.expectedVersion,
          enabled: value.enabled,
          authorizer_client_id: value.authorizerClientId.trim(),
          actors: value.actors.map((actor) => ({
            client_id: actor.clientId.trim(),
            profile: actor.profile as 'catalogue' | 'billing' | 'runtime',
            actor_type: actor.actorType as 'user' | 'service',
            enabled: actor.enabled,
          })),
        };
      },
    );
  }

  private markSectionPristine(section: ProductSaveSection): void {
    switch (section) {
      case 'general':
        this.form.controls.name.markAsPristine();
        this.form.controls.description.markAsPristine();
        this.form.controls.checkoutBranding.markAsPristine();
        break;
      case 'delegated-access':
        this.form.controls.delegatedAccess.markAsPristine();
        break;
      case 'policy':
        this.form.controls.policy.markAsPristine();
        break;
      case 'entitlements':
        this.productEntitlements?.markAsPristine();
        break;
    }
  }

  private sectionLabel(section: ProductSaveSection): string {
    switch (section) {
      case 'general':
        return 'Product details saved';
      case 'delegated-access':
        return 'Delegated access saved';
      case 'policy':
        return 'Billing policy saved';
      case 'entitlements':
        return 'Entitlements saved';
    }
  }

  private createCheckoutConfigurationGroup(
    configuration?: ProductCheckoutConfiguration,
  ): CheckoutConfigurationForm {
    return this.formBuilder.group({
      environment: this.formBuilder.nonNullable.control(
        configuration?.environment ?? '',
        [Validators.required, Validators.pattern(/^[a-z][a-z0-9-]{0,62}$/)],
      ),
      baseUrl: this.formBuilder.nonNullable.control(
        configuration?.base_url ?? '',
        [Validators.required, Validators.maxLength(2048)],
      ),
      returnUrls: this.formBuilder.nonNullable.control(
        configuration?.return_urls.join('\n') ?? '',
        Validators.required,
      ),
      version: this.formBuilder.nonNullable.control(
        configuration?.version ?? 0,
      ),
    });
  }

  private createDelegationActorGroup(
    actor?: ProductDelegationConfigurationInput['actors'][number],
  ): DelegationActorForm {
    return this.formBuilder.group({
      clientId: this.formBuilder.nonNullable.control(actor?.client_id ?? '', [
        Validators.required,
        Validators.maxLength(255),
      ]),
      profile: this.formBuilder.nonNullable.control<DelegationProfile>(
        actor?.profile ?? 'billing',
      ),
      actorType: this.formBuilder.nonNullable.control<DelegationActorType>(
        actor?.actor_type ?? 'service',
      ),
      enabled: this.formBuilder.nonNullable.control(actor?.enabled ?? true),
    });
  }

  private createDelegationConfigurationDraft(
    configuration?: DelegationConfigurationForm,
  ): DelegationConfigurationDraft {
    const draft = this.formBuilder.group({
      environment: this.formBuilder.nonNullable.control(
        configuration?.controls.environment.value ?? 'development',
        [
          Validators.required,
          Validators.maxLength(63),
          Validators.pattern(/^[a-z][a-z0-9-]{0,62}$/),
        ],
      ),
      enabled: this.formBuilder.nonNullable.control(
        configuration?.controls.enabled.value ?? true,
      ),
      authorizerClientId: this.formBuilder.nonNullable.control(
        configuration?.controls.authorizerClientId.value ?? '',
        [Validators.required, Validators.maxLength(255)],
      ),
    });
    if (configuration && configuration.controls.expectedVersion.value > 0) {
      draft.controls.environment.disable();
    }
    return draft;
  }

  private createDelegationConfigurationGroup(
    configuration?:
      ProductDelegationConfigurationInput | ProductDelegationConfiguration,
  ): DelegationConfigurationForm {
    const group = this.formBuilder.nonNullable.group({
      environment: [configuration?.environment ?? 'development'],
      expectedVersion: [
        configuration
          ? 'version' in configuration
            ? configuration.version
            : configuration.expected_version
          : 0,
      ],
      enabled: [configuration?.enabled ?? true],
      authorizerClientId: [configuration?.authorizer_client_id ?? ''],
      actors: this.formBuilder.array<DelegationActorForm>(
        (configuration?.actors ?? []).map((actor) =>
          this.createDelegationActorGroup(actor),
        ),
      ),
    });
    if (configuration && 'version' in configuration) {
      group.controls.environment.disable();
    }
    return group;
  }

  private billingPolicy(): BillingPolicy {
    const value = this.form.controls.policy.getRawValue();
    return {
      schema_version: 1,
      customer: {
        scope: value.customerScope as BillingPolicy['customer']['scope'],
        free_allowance: value.freeAllowance,
        ownership_change:
          value.ownershipChange as BillingPolicy['customer']['ownership_change'],
        ownership_transfer:
          value.ownershipTransfer as BillingPolicy['customer']['ownership_transfer'],
        ineligible_owner_action:
          value.ineligibleOwnerAction as BillingPolicy['customer']['ineligible_owner_action'],
      },
      onboarding: {
        allow_without_subscription: value.allowWithoutSubscription,
        initial_plan:
          value.initialPlan as BillingPolicy['onboarding']['initial_plan'],
        ineligible_action:
          value.onboardingIneligibleAction as BillingPolicy['onboarding']['ineligible_action'],
        deletion_retention:
          value.deletionRetention as BillingPolicy['onboarding']['deletion_retention'],
      },
      catalogue: {
        access: value.catalogueAccess as BillingPolicy['catalogue']['access'],
        required_before_account: value.catalogueRequired,
        presentation_fields: this.csv(value.presentationFields),
        trial_enabled: value.trialEnabled,
        trial_days: value.trialDays,
        trial_conversion:
          value.trialConversion as BillingPolicy['catalogue']['trial_conversion'],
      },
      lifecycle: {
        free_to_paid: 'immediate_after_capture',
        paid_to_paid:
          value.paidToPaid as BillingPolicy['lifecycle']['paid_to_paid'],
        downgrade: 'period_end',
        cancellation_default:
          value.cancellationDefault as BillingPolicy['lifecycle']['cancellation_default'],
        allow_immediate_cancel: value.allowImmediateCancel,
        immediate_cancel_refund:
          value.immediateCancelRefund as BillingPolicy['lifecycle']['immediate_cancel_refund'],
        allow_cancellation_withdraw: value.allowCancellationWithdraw,
        reactivation:
          value.reactivation as BillingPolicy['lifecycle']['reactivation'],
        over_limit: value.overLimit as BillingPolicy['lifecycle']['over_limit'],
        renewal: value.renewal as BillingPolicy['lifecycle']['renewal'],
        grace_period_days: value.gracePeriodDays,
        dunning: value.dunning as BillingPolicy['lifecycle']['dunning'],
        expiration:
          value.expiration as BillingPolicy['lifecycle']['expiration'],
        refund_entitlements:
          value.refundEntitlements as BillingPolicy['lifecycle']['refund_entitlements'],
        chargeback_entitlements:
          value.chargebackEntitlements as BillingPolicy['lifecycle']['chargeback_entitlements'],
      },
      projection: {
        fresh_seconds: value.freshSeconds,
        degraded_seconds: value.degradedSeconds,
        fail_closed_operations: this.csv(value.failClosedOperations),
        refresh_seconds: value.refreshSeconds,
        reconciliation_seconds: value.reconciliationSeconds,
      },
      checkout: {
        allowed_redirect_origins: this.lines(value.redirectOrigins),
        presentation:
          value.checkoutPresentation as BillingPolicy['checkout']['presentation'],
        recurring_mandate: value.recurringMandate,
        confirmation:
          value.confirmation as BillingPolicy['checkout']['confirmation'],
      },
    };
  }

  private setPolicy(policy: BillingPolicy): void {
    this.form.controls.policy.reset({
      customerScope: policy.customer.scope,
      freeAllowance: policy.customer.free_allowance,
      ownershipChange: policy.customer.ownership_change,
      ownershipTransfer: policy.customer.ownership_transfer,
      ineligibleOwnerAction: policy.customer.ineligible_owner_action,
      allowWithoutSubscription: policy.onboarding.allow_without_subscription,
      initialPlan: policy.onboarding.initial_plan,
      onboardingIneligibleAction: policy.onboarding.ineligible_action,
      deletionRetention: policy.onboarding.deletion_retention,
      catalogueAccess: policy.catalogue.access,
      catalogueRequired: policy.catalogue.required_before_account,
      presentationFields: policy.catalogue.presentation_fields.join(', '),
      trialEnabled: policy.catalogue.trial_enabled,
      trialDays: policy.catalogue.trial_days,
      trialConversion: policy.catalogue.trial_conversion,
      paidToPaid: policy.lifecycle.paid_to_paid,
      cancellationDefault: policy.lifecycle.cancellation_default,
      allowImmediateCancel: policy.lifecycle.allow_immediate_cancel,
      immediateCancelRefund: policy.lifecycle.immediate_cancel_refund,
      allowCancellationWithdraw: policy.lifecycle.allow_cancellation_withdraw,
      reactivation: policy.lifecycle.reactivation,
      overLimit: policy.lifecycle.over_limit,
      renewal: policy.lifecycle.renewal,
      gracePeriodDays: policy.lifecycle.grace_period_days,
      dunning: policy.lifecycle.dunning,
      expiration: policy.lifecycle.expiration,
      refundEntitlements: policy.lifecycle.refund_entitlements,
      chargebackEntitlements: policy.lifecycle.chargeback_entitlements,
      freshSeconds: policy.projection.fresh_seconds,
      degradedSeconds: policy.projection.degraded_seconds,
      failClosedOperations: policy.projection.fail_closed_operations.join(', '),
      refreshSeconds: policy.projection.refresh_seconds,
      reconciliationSeconds: policy.projection.reconciliation_seconds,
      redirectOrigins: (policy.checkout.allowed_redirect_origins ?? []).join(
        '\n',
      ),
      checkoutPresentation: policy.checkout.presentation,
      recurringMandate: policy.checkout.recurring_mandate,
      confirmation: policy.checkout.confirmation,
    });
  }

  private csv(value: string): string[] {
    return value
      .split(',')
      .map((entry) => entry.trim())
      .filter(Boolean);
  }

  private lines(value: string): string[] {
    return value
      .split(/\r?\n/)
      .map((entry) => entry.trim().replace(/\/$/, ''))
      .filter(Boolean);
  }

  private textLines(value: string): string[] {
    return value
      .split(/\r?\n/)
      .map((entry) => entry.trim())
      .filter(Boolean);
  }

  private humanize(value: string): string {
    const words = value.replaceAll('_', ' ').trim();
    return words ? `${words[0].toUpperCase()}${words.slice(1)}` : value;
  }

  private optionCopy(
    path: string,
    value: string,
  ): Readonly<{ label: string; description: string }> | undefined {
    return (
      POLICY_PATH_OPTION_COPY[`${path}:${value}`] ?? POLICY_OPTION_COPY[value]
    );
  }

  private returnUrl(): string {
    return catalogueReturnUrl(
      this.route.snapshot.queryParamMap.get('burl'),
      '/app/catalogue',
    );
  }
}
