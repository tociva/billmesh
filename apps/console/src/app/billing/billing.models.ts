export type PaidResourceStatus =
  | 'requires_payment'
  | 'processing'
  | 'completed'
  | 'failed'
  | 'expired'
  | 'cancelled';

export type TransitionStatus = PaidResourceStatus;

export interface Checkout {
  presentation: 'redirect';
  url: string;
  expires_at: string;
  success_url: string;
  cancel_url: string;
}

export interface SubscriptionTransition {
  id: string;
  plan_name: string;
  status: TransitionStatus;
  payment_id: string | null;
  snapshot_url: string;
  checkout: Checkout | null;
}

export interface BillingSnapshot {
  revision: number;
  subscription: {
    status: string;
    effective_plan: { name: string };
  } | null;
  pending_transition: {
    id: string;
    status: 'requires_payment' | 'processing';
  } | null;
}

export interface CreditPack {
  id: string;
  name: string;
  credits: number;
  price_minor: number;
  currency: string;
  validity_days: number | null;
}

export interface CreditPackPurchase {
  id: string;
  credit_pack_id: string;
  credits: number;
  status: PaidResourceStatus;
  failure_code: string | null;
  revision: number;
  checkout: Checkout | null;
}
