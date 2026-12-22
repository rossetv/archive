# Archive behind Cloudflare Access

With a gateway in front of Archive, here Cloudflare Access, Archive checks the Access token (header `Cf-Access-Jwt-Assertion`) on every request: signature, issuer, audience and expiry. It finds the user by the token's email, so the person must already be an invited Archive user; anyone else Access lets in is refused.

So to add somebody, invite them in Archive and add the same email to the allow policy of the Web app application (and of MCP, if they will connect Claude). Without that, Access stops them before they reach Archive.

## Set up

Create three Access applications for your hostname (here `archive.example.com`):

| Application | Path | Policy | Audience used for |
|---|---|---|---|
| Web app | `archive.example.com` | your allow policy | web audience |
| MCP | `archive.example.com/mcp` | your allow policy, with Managed OAuth for Claude connectors | MCP audience |
| Upload links | `archive.example.com/drop/*` | Bypass | none |

Then in Archive, Settings, Sign-in, choose "A gateway in front of Archive" and enter your team domain (`<team>.cloudflareaccess.com`) and the two audience tags (the application "Audience (AUD) tag" of the first two applications). Open Archive through Access to do it: Archive checks a change of mode, team domain or web audience against your own Access token and refuses it otherwise. The account Access signs you in as must be an Archive user with every permission and every collection.

The Bypass application is needed because Claude's code sandbox posts files to `/drop/*` with no Access login. The link is one-time, lasts about 15 minutes, and is the only route that works without signing in. Without the Bypass application, uploads from Claude fail.

Archive must be able to reach Cloudflare's public key endpoint on `<team>.cloudflareaccess.com` to verify tokens.

Cloudflare's free plan refuses any request over 100 MB, so a file just under Archive's own 100 MB limit can still be refused on the way.

## Wrong audience, locked out

Run `docker exec archive /archive recover`, open the printed link, and fix the setting.
