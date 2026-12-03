import type { HostedCheckout, PaidResourceStatus } from '@billmesh/api-client';

export type { PaidResourceStatus } from '@billmesh/api-client';

export type TransitionStatus = PaidResourceStatus;

export type Checkout = HostedCheckout;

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
