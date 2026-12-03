import { TestBed } from '@angular/core/testing';
import {
  ProviderLaunchService,
  PROVIDER_MODULES,
} from './provider-launch.service';

describe('provider SDK import boundary', () => {
  it('keeps provider modules inside the hosted checkout application', async () => {
    expect(Object.keys(PROVIDER_MODULES)).toEqual(['razorpay']);
    expect(PROVIDER_MODULES.razorpay.modulePath).toBe(
      './providers/razorpay.provider',
    );
    await expect(PROVIDER_MODULES.razorpay.load()).resolves.toMatchObject({
      launchRazorpay: expect.any(Function),
    });
  });

  it('rejects an unconfigured adapter before loading provider code', async () => {
    const service = TestBed.inject(ProviderLaunchService);
    await expect(
      service.launch(
        { adapter: 'consumer-selected', mode: 'sdk', sdkUrl: null, config: {} },
        {
          success: vi.fn(),
          dismiss: vi.fn(),
          failure: vi.fn(),
        },
      ),
    ).rejects.toThrow('unavailable');
  });
});
