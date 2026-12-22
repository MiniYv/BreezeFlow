export default {
  title: "Sign in",
  subtitle: "Paste the access token printed at startup",
  tokenLabel: "Access token",
  tokenPlaceholder: "Contents of webui-token",
  submit: "Continue",
  submitting: "Verifying",
  hint: "The token file lives in the data folder next to the executable",
  totpLabel: "Two factor code",
  totpPlaceholder: "Enter the 6 digit code",
  errors: {
    empty: "Token is required",
    invalid: "Token rejected",
    network: "Service unreachable",
    totpRequired: "Two factor is enabled, enter the 6 digit code from your authenticator",
    totp: "The code is wrong or expired",
  },
};
