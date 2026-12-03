import { parseCheckoutConfig } from './checkout-config.service';

describe('checkout runtime configuration', () => {
  const valid = {
    apiBaseUrl: 'https://api.billme.sh/',
    assetOrigins: ['https://assets.billme.sh'],
    pollDelaysMs: [1000, 2000],
    releaseId: '7b7b4c2.release-1',
  };

  it('retains a bounded release identifier for rollout verification', () => {
    expect(parseCheckoutConfig(valid)).toEqual({
      ...valid,
      apiBaseUrl: 'https://api.billme.sh',
    });
  });

  it.each(['', 'release with spaces', 'release/branch', 'x'.repeat(129)])(
    'rejects unsafe release identifier %j',
    (releaseId) => {
      expect(() => parseCheckoutConfig({ ...valid, releaseId })).toThrow(
        'release identifier',
      );
    },
  );
});
