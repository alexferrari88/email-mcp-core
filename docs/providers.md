# IMAP and SMTP provider settings

Email MCP Core uses a mailbox password or an app password over TLS. The examples below follow provider documentation. The test suite uses controlled local mail servers. Live accounts at these providers have yet to be verified.

## OVHcloud Zimbra Starter

Use the full mailbox address for both usernames and the mailbox password for both passwords. The example uses OVHcloud's Europe endpoints. If your mailbox is hosted in OVHcloud's Americas or Asia-Pacific region, check the `.ovh.ca` endpoints in the official guide. [OVHcloud Zimbra client setup](https://docs.ovhcloud.com/en/guides/web-cloud/email-and-collaborative-solutions/zimbra/mail-apps)

```json
{
  "accounts": [
    {
      "id": "zimbra",
      "address": "person@example.com",
      "imap": {
        "host": "imap.mail.ovh.net",
        "port": 993,
        "tls": "tls",
        "username": "person@example.com",
        "password_env": "ZIMBRA_MAIL_PASSWORD"
      },
      "smtp": {
        "host": "smtp.mail.ovh.net",
        "port": 465,
        "tls": "tls",
        "username": "person@example.com",
        "password_env": "ZIMBRA_MAIL_PASSWORD"
      }
    }
  ]
}
```

Set `ZIMBRA_MAIL_PASSWORD` in the server process environment, or replace both `password_env` fields with `password_file` pointing to a private mounted secret. This example starts read-only. Add `"permissions": {"send": true}` to the account when you want to enable SMTP submission. See [configuration and setup](../README.md).

## Gmail, Fastmail and iCloud Mail

Copy the account you need from [the app-password examples](../examples/app-password-providers.json). Replace the placeholder addresses and usernames and set the matching password variable. Set `address` to the full sending address.

| Provider | IMAP `host`, `port`, `tls` | SMTP `host`, `port`, `tls` | Username and password |
| --- | --- | --- | --- |
| Gmail | `imap.gmail.com`, `993`, `tls` | `smtp.gmail.com`, `587`, `starttls` | Full Gmail address for both. Use a Google app password where allowed. [Server settings](https://developers.google.com/workspace/gmail/imap/imap-smtp), [App passwords](https://support.google.com/accounts/answer/185833) |
| Fastmail | `imap.fastmail.com`, `993`, `tls` | `smtp.fastmail.com`, `465`, `tls` | Full Fastmail login address and a mail app password for both. Fastmail Basic excludes IMAP and SMTP. [Server settings](https://www.fastmail.help/hc/en-us/articles/1500000278342-Server-names-and-ports) |
| iCloud Mail | `imap.mail.me.com`, `993`, `tls` | `smtp.mail.me.com`, `587`, `starttls` | Apple documents the mailbox name before `@` for IMAP and the full iCloud address for SMTP. Try the full address for IMAP if the mailbox name fails. Use an Apple app-specific password for both. [Server settings](https://support.apple.com/en-mt/102525), [App-specific passwords](https://support.apple.com/en-us/102654) |

Google app passwords require 2-Step Verification. Eligibility depends on the account and workplace policy. Accounts that require Google OAuth for IMAP or SMTP need an email client that supports it. The OAuth described in [client setup](clients.md) authenticates access to the MCP endpoint.

## Custom domain or self-hosted mail

Get the client-facing IMAP and SMTP submission endpoints from your mail host. For a typical Dovecot and Postfix setup, substitute an address such as `mail.example.com` for both hosts, use IMAP `993` with `tls`, and use SMTP `587` with `starttls`. Set `username` separately on each endpoint if the server expects different login names. For IMAP STARTTLS, use `143` with `starttls` when offered by your host.

The configured hostname must match the service's TLS certificate. Install any private CA in the trust store used by the server process. Use `drafts_folder` and `sent_folder` if the server omits or mislabels the corresponding special-use folders. Leave `save_sent` off when your provider files submitted mail in Sent automatically.
