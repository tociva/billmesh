export const CHECKOUT_CONTENT_SECURITY_POLICY = [
  "default-src 'none'",
  "base-uri 'none'",
  "form-action 'none'",
  "frame-ancestors 'none'",
  "object-src 'none'",
  "script-src 'self' https://checkout.razorpay.com",
  "style-src 'self'",
  "img-src 'self' data: https://assets.billme.sh https://cdn.razorpay.com",
  "connect-src 'self' https://api-dev.billme.sh https://api.razorpay.com",
  'frame-src https://api.razorpay.com https://checkout.razorpay.com',
  "font-src 'self'",
  "worker-src 'none'",
  "manifest-src 'none'",
].join('; ');

export const CHECKOUT_SECURITY_HEADERS = {
  'Cache-Control': 'no-store',
  'Referrer-Policy': 'no-referrer',
  'X-Content-Type-Options': 'nosniff',
  'X-Frame-Options': 'DENY',
  'Permissions-Policy': 'camera=(), microphone=(), geolocation=(), payment=()',
  'Content-Security-Policy': CHECKOUT_CONTENT_SECURITY_POLICY,
} as const;
