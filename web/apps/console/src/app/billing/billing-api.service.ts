import { Injectable, inject } from '@angular/core';
import { BillmeshApiClient } from '@billmesh/api-client';
import { firstValueFrom } from 'rxjs';
import type {
  BillingSnapshot,
  CreditPack,
  CreditPackPurchase,
  SubscriptionTransition,
} from './billing.models';

@Injectable({ providedIn: 'root' })
export class BillingApiService {
  private readonly api = inject(BillmeshApiClient);

  getSnapshot(): Promise<BillingSnapshot> {
    return firstValueFrom(this.api.get<BillingSnapshot>('/billing-snapshot'));
  }

  listCreditPacks(): Promise<readonly CreditPack[]> {
    return firstValueFrom(this.api.get<readonly CreditPack[]>('/credit-packs'));
  }

  createCreditPackPurchase(
    creditPackId: string,
    idempotencyKey: string,
    successUrl: string,
    cancelUrl: string,
  ): Promise<CreditPackPurchase> {
    return firstValueFrom(
      this.api.post<
        CreditPackPurchase,
        { credit_pack_id: string; success_url: string; cancel_url: string }
      >(
        '/credit-pack-purchases',
        {
          credit_pack_id: creditPackId,
          success_url: successUrl,
          cancel_url: cancelUrl,
        },
        { headers: { 'Idempotency-Key': idempotencyKey } },
      ),
    );
  }

  getCreditPackPurchase(id: string): Promise<CreditPackPurchase> {
    return firstValueFrom(
      this.api.get<CreditPackPurchase>(
        `/credit-pack-purchases/${encodeURIComponent(id)}`,
      ),
    );
  }

  getTransition(id: string): Promise<SubscriptionTransition> {
    return firstValueFrom(
      this.api.get<SubscriptionTransition>(
        `/subscription-transitions/${encodeURIComponent(id)}`,
      ),
    );
  }
}
