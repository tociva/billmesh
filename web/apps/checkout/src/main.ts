import { bootstrapApplication } from '@angular/platform-browser';
import { appConfig } from './app/app.config';
import { CheckoutAppComponent } from './app/checkout-app.component';

bootstrapApplication(CheckoutAppComponent, appConfig).catch(() => {
  document.body.textContent = 'Secure checkout could not start. Please reload.';
});
