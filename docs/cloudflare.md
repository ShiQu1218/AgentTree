# Connecting computers through Cloudflare

Computers normally find each other through Tailscale. A computer can also reach its peers through [Cloudflare Tunnel](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/), protected by [Cloudflare Access](https://developers.cloudflare.com/cloudflare-one/access-controls/). Both work side by side:

- A peer that Tailscale reaches is always reached through Tailscale.
- Cloudflare carries the peers that Tailscale does not reach, including computers that do not run Tailscale at all.

Only daemons talk through Cloudflare. The canvas still opens on the computer itself with `agenttree open`.

## What you need

- A domain on Cloudflare and a Zero Trust team (`<team>.cloudflareaccess.com`).
- `cloudflared` on every computer that should be reachable through Cloudflare.

## Set up each computer

Do these steps once per computer. The example computer is `pc1`.

1. **Service token.** In Zero Trust, create a service token named after the computer. Keep its Client ID and Client Secret. Every computer gets its own token; never share one.
2. **Tunnel.** Create a tunnel on the computer with one public hostname, for example `pc1.example.com`, pointing at `http://127.0.0.1:7718`. Leave the HTTP Host header setting alone.
3. **Access application.** Add a self-hosted application for exactly that hostname. Give it one policy with the action **Service Auth** that includes the service tokens of the *other* computers. Copy the application's AUD tag. Use one application per computer; see [Security](#security).
4. **Machine ID.** Start AgentTree once. The computer's machine ID is the `machine` value in `settings.json` in the data folder (`%APPDATA%\AgentTree` on Windows, `~/.config/agenttree` on Linux). The other computers need it for their peer list.
5. **Configuration.** Write `cloudflare.json` in the data folder, then restart AgentTree. On Linux run `chmod 600 cloudflare.json`; AgentTree refuses a file other users can read.

```json
{
  "teamDomain": "yourteam.cloudflareaccess.com",
  "audience": "AUD tag of the application protecting pc1.example.com",
  "hostname": "pc1.example.com",
  "clientId": "Client ID of pc1's service token",
  "clientSecret": "Client Secret of pc1's service token",
  "peers": [
    {
      "machine": "machine ID of pc2",
      "name": "pc2",
      "hostname": "pc2.example.com",
      "clientId": "Client ID of pc2's service token"
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `teamDomain` | Your Zero Trust team domain. |
| `audience` | AUD tag of the Access application that protects this computer's hostname. |
| `hostname` | This computer's public hostname, without `https://`. |
| `listen` | Optional. The loopback address `cloudflared` forwards to. Default `127.0.0.1:7718`. Only loopback addresses are accepted. |
| `clientId`, `clientSecret` | This computer's own service token. |
| `withoutTailscale` | Optional. `true` for a computer that does not run Tailscale. It gets a generated machine ID on first start and never asks Tailscale for anything. |
| `peers` | The other computers. `machine`, `hostname` and `clientId` are required; `name` is what the canvas shows. |

Two computers see each other only when each lists the other. A change to `cloudflare.json` takes effect when AgentTree restarts. A mistake in the file is written to `agenttree.log`; the computer then runs without Cloudflare.

## Security

A request through Cloudflare is accepted only when all of these hold:

- It carries a token signed by your team's Access keys, for this computer's application, that has not expired.
- The token was issued to a service token, not to a signed-in person.
- That service token is the `clientId` of a listed peer.

Such a peer is treated exactly like a Tailscale peer: it can view and edit the canvas, and **Allow access** and **Allow remote plugin install** limit it in the same way. It can never change those settings.

What you should know before using it:

- **Cloudflare can read this traffic.** Cloudflare ends the TLS connection, so terminal output, file contents and node settings pass through it unencrypted. Tailscale traffic is encrypted end to end; prefer it where it works.
- **Use one Access application per computer.** A token issued for one application is valid for every hostname that application covers. With one shared application, a compromised peer could reuse a token it received from another computer to pose as that computer elsewhere.
- **Keep the application's session duration short.** A token Access has already issued stays valid until it expires, even after you revoke the service token.
- **Check that Access keeps the secret to itself.** A computer sends its one secret to Access for every peer it calls. Cloudflare does not document whether Access removes the `CF-Access-Client-Secret` header before it forwards the request. If it does not, every peer you call learns your secret. To check, point a test hostname at a program that prints the headers it receives and call it with a service token.
- **Give every computer its own service token** and list only tokens of computers you control in the Access policy. Anyone holding a listed token and its secret is that computer.
- **Protect `cloudflare.json`.** It holds this computer's secret. The secret is sent only over HTTPS to the hostnames in `peers`.
- **Remove a computer in three places:** delete its entry from every `peers` list, remove its service token from the Access policies, and revoke the token.
- **Service tokens expire** (after one year by default). An expired token makes that computer show as offline to its peers until you renew it.

## Limits

- Cloudflare gives up on a request that has not started answering within 100 seconds. Long tool calls and slow plugin installs that work over Tailscale can fail over Cloudflare.
- The canvas cannot be opened through Cloudflare from a browser.
