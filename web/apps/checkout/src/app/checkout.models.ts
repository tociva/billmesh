export type PayableState =
  | 'requires_payment'
  | 'processing'
  | 'completed'
  | 'failed'
  | 'cancelled'
  | 'expired';

export type CheckoutViewState =
  | 'loading'
  | 'requires_payment'
  | 'launching'
  | 'processing'
  | 'completed'
  | 'failed'
  | 'cancelled'
  | 'expired'
  | 'offline';

export interface MerchantBrand {
  displayName: string;
  logoUrl: string | null;
  accentColor: string;
}

export interface CheckoutDisplayModel {
  merchant: MerchantBrand;
  productName: string;
  itemName: string;
  itemDescription: string | null;
  amountMinor: string;
  currency: string;
}

export interface CheckoutSessionView {
  state: PayableState;
  expiresAt: string;
  successUrl: string;
  cancelUrl: string;
  display: CheckoutDisplayModel;
  failureCode: string | null;
}

export interface ProviderLaunchData {
  adapter: string;
  mode: 'sdk' | 'redirect';
  sdkUrl: string | null;
  config: Record<string, string | number | boolean>;
}

export interface ProviderSignals {
  success(): void;
  dismiss(): void;
  failure(): void;
}
