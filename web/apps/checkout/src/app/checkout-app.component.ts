import { Component, effect, inject } from '@angular/core';
import type { OnDestroy, OnInit } from '@angular/core';
import { CHECKOUT_ACCESSIBILITY_STYLES } from './checkout-accessibility.styles';
import { CheckoutFlowService } from './checkout-flow.service';
import { formatMinorUnits } from './money';

@Component({
  selector: 'billmesh-checkout-root',
  templateUrl: './checkout-app.component.html',
  styles: [CHECKOUT_ACCESSIBILITY_STYLES],
})
export class CheckoutAppComponent implements OnInit, OnDestroy {
  protected readonly flow = inject(CheckoutFlowService);
  protected readonly money = formatMinorUnits;
  private readonly recover = () => void this.flow.retry();

  constructor() {
    effect(() => {
      this.flow.state();
      queueMicrotask(() =>
        document.querySelector<HTMLElement>('[data-checkout-status]')?.focus(),
      );
    });
  }

  ngOnInit(): void {
    window.addEventListener('online', this.recover);
    window.addEventListener('pageshow', this.recover);
    void this.flow.initialize();
  }

  ngOnDestroy(): void {
    window.removeEventListener('online', this.recover);
    window.removeEventListener('pageshow', this.recover);
  }

  protected launch(): void {
    void this.flow.launch();
  }
  protected cancel(): void {
    void this.flow.cancel();
  }
  protected retry(): void {
    void this.flow.retry();
  }
}
