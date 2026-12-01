import { Component, computed, inject } from '@angular/core';
import type { OnInit } from '@angular/core';
import { CheckoutFlowService } from './checkout-flow.service';

@Component({
  selector: 'billmesh-billing-checkout',
  templateUrl: './billing-checkout.component.html',
  styleUrl: './billing-checkout.component.css',
})
export class BillingCheckoutComponent implements OnInit {
  protected readonly flow = inject(CheckoutFlowService);
  protected readonly busy = computed(() =>
    ['loading', 'opening', 'processing'].includes(this.flow.state()),
  );
  protected readonly canPay = computed(() => this.flow.state() === 'ready');
  protected readonly canRetry = computed(() =>
    ['failed', 'offline'].includes(this.flow.state()),
  );

  ngOnInit(): void {
    void this.flow.initialize();
  }

  protected pay(): void {
    this.flow.pay();
  }

  protected retry(): void {
    void this.flow.retry();
  }
}
