# The security log

Outhaul can record who signed in, who was refused, and who changed what. It is
off unless you set this in `/etc/outhaul.env` and restart Outhaul:

```
OUTHAUL_SECURITY_LOG=on
```

System admins then have a **Security** page, with the newest events first. Each
event is also one line in Outhaul's own log.

## What is recorded

| On the page | In the log | When |
| --- | --- | --- |
| Signed in | `sign_in` | A password or SSO sign-in, to Outhaul or to a protected route |
| Sign-in refused | `sign_in_failed` | A wrong password, a name locked by `OUTHAUL_SIGNIN_BACKOFF`, or an SSO sign-in that was refused |
| Git | `git` | A push key or push token was used to push, fetch or clone |
| Git refused | `git_refused` | An SSH connection with no known push key, or a push token that isn't valid or has expired |
| Git not allowed | `git_denied` | A valid key or token whose owner may not use that app, whose last SSO sign-in is too old, or that is limited to other apps |
| Change | `change` | Someone changed who can get in, what they may do or what is open to the internet, or removed something for good |

Changes are: accounts, roles, password resets and changes; project members; push
keys and tokens, with the apps a new one is limited to; domains added, moved or removed, and sign-in turned on or off
for one; previews of forks; webhook secrets; SSO, the tunnel, the SSH address,
git sources and backup destinations; updates; apps, projects, databases and
volumes removed, and restores. A request that changed nothing isn't recorded.

Not recorded: deploys, builds and environment variables, requests to your apps,
and sign-ins that an app handles itself. Outhaul sees only its own sign-ins.

`outhaul admin create` is recorded whether or not the setting is on, because it
can't see the service's settings. It has no account or address: someone with a
shell on the server ran it.

## What an event holds

The time, the account, the address the request came from, and a short
description. It never holds a password, a token, a setup link or a secret. A
name typed at sign-in is kept only when an account has it, because people type
their password into the username box by mistake.

Events are kept for 90 days, and at most about 10,000 of each kind, so a flood
of failed sign-ins can't push out the record of changes. They hold people's
names and addresses, and travel with a
[state backup](STATE-BACKUP.md). Turning the setting off stops recording and
hides the page; what was recorded still goes after 90 days.

A system admin can't edit the log in Outhaul, but anyone with root on the
server can edit the database. To keep a copy they can't reach, send the
server's journal elsewhere.

### Floods

A stranger can cause refusals for nothing, so each minute Outhaul records at
most 10 from one address (one `/64` for IPv6) and 100 in all. The rest are
counted, and the count is recorded as one event when the minute is over.

## Which address is shown

It is the address Traefik saw, or the one a trusted proxy reported. Behind a CDN
or a Cloudflare Tunnel that is the CDN's or the tunnel's own address until you
set `OUTHAUL_TRUSTED_PROXIES`; see [BEHIND-A-PROXY.md](BEHIND-A-PROXY.md).
Over SSH, and on the admin port, it is the connection's own address.

## Blocking addresses with fail2ban

Outhaul only records. If visitors reach the server directly, fail2ban can read
the lines and block an address. A line looks like this:

```
security: sign_in_failed addr=203.0.113.5 account="admin" detail="password"
```

`/etc/fail2ban/filter.d/outhaul.conf`:

```
[Definition]
failregex = ^\s*\S+ outhaul\[\d+\]: (?:[\d/]+ [\d:]+ )?security: (?:sign_in_failed|git_refused) addr=<ADDR> (?!.*detail="SSO: )
journalmatch = _SYSTEMD_UNIT=outhaul.service
```

Keep the start of the pattern: other lines can quote text a visitor sent, and an
unanchored pattern would let them get someone else blocked. SSO refusals are
left out because a fault at the provider looks the same for everyone.

`/etc/fail2ban/jail.d/outhaul.conf`:

```
[outhaul]
enabled  = true
backend  = systemd
filter   = outhaul
maxretry = 8
findtime = 10m
bantime  = 1h
action   = iptables-allports[name=outhaul, chain=INPUT]
           iptables-allports[name=outhaul-docker, chain=DOCKER-USER]
```

Both actions are needed. Ports Docker publishes, Traefik's among them, don't pass
through `INPUT` or ufw, so a block there alone would leave the website open.
The git-push SSH port and the admin port do pass through `INPUT`.

**Don't do this behind a CDN or a tunnel.** Connections come from the CDN, so
blocking a visitor's address at the server does nothing, and blocking the CDN's
address cuts everyone off. Block at the CDN instead.

The filter has been checked with fail2ban's own `fail2ban-regex`; the jail hasn't
been run on a live server yet, so check that a block works before relying on it.

Add your own address to `ignoreip` first, or a few wrong passwords lock you out.
