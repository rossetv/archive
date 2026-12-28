# Cloudflare Access

![Three Access applications on one hostname. Web app: archive.example.com with your allow policy, for people. MCP: archive.example.com/mcp with your allow policy and Managed OAuth, for Claude. Upload links: archive.example.com/drop with a Bypass policy, for files Claude sends.](images/cloudflare.svg)

## Set up

1. In Cloudflare Zero Trust, create the three applications above, with your own hostname. Without the Bypass one, Claude cannot send files. Its path is `/drop`: `/drop/*` would leave out `/drop` itself. If you set [`ARCHIVE_UPLOAD_URL`](running.md#separate-doors-for-uploads), Claude sends to that address instead, so it too must need no sign-in.
2. Add a WAF rule that blocks `/drop` and everything under it except `POST /drop`, and a rate limiting rule for that path.
3. Open Archive through Access, as a user with every permission and every collection. Archive tests the new settings with your own sign-in and refuses them if they are wrong.
4. In **Settings, Sign-in**, open **For whoever runs the server** and press **Use a gateway**. Enter your **Team domain** (`<team>.cloudflareaccess.com`), the **Web app AUD tag** and the **Claude (/mcp) AUD tag**, then press **Check it and switch**.
5. Back on **Sign-in**, under **For whoever runs the server**, press **Trusted proxies** and enter the one address your tunnel or proxy connects from, and the header it sets (`CF-Connecting-IP` for a tunnel straight to Archive). Without this, every sender shares one limit, so one of them can use it up for all. [Running Archive](running.md) says which headers are safe to name.

On a new install, the setup screens ask for the same values.

## Add a person

Do both, with the same email address:

- invite them in Archive, under **Settings, People** (**Invite**), and send them the link it makes;
- add them to the allow policy of the Web app, and of MCP if they use Claude.

## Limits

- Archive must be able to reach `<team>.cloudflareaccess.com`, to check the tokens.
- Cloudflare's free plan refuses requests over 100 MB, so a file just under Archive's own 100 MB limit can fail.

Wrong value, and nobody can get in? See [Locked out](locked-out.md).
