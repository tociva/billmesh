/** Provider-neutral states shared by every Billmesh payable resource. */
export type PaidResourceStatus =
  | 'requires_payment'
  | 'processing'
  | 'completed'
  | 'failed'
  | 'expired'
  | 'cancelled';

/**
 * The only checkout presentation contract exposed to consuming applications.
 * Provider launch data deliberately does not belong in this type.
 */
export interface HostedCheckout {
  presentation: 'redirect';
  url: string;
  expires_at: string;
  success_url: string;
  cancel_url: string;
}

export interface SubscriptionTransitionCheckoutResource {
  id: string;
  status: PaidResourceStatus;
  checkout: HostedCheckout | null;
}

export interface CreditPackPurchaseCheckoutResource {
  id: string;
  status: PaidResourceStatus;
  checkout: HostedCheckout | null;
}
