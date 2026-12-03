# Security policy

## Reporting a vulnerability

Please report it privately: open the **Security** tab of this repository and choose **Report a vulnerability**. Don't open a public issue for it.

Useful to include: what an attacker can do, the steps or a proof of concept, and the version (`/health` shows it). We reply within a few working days and tell you when a fix is released.

## Scope

In scope: this code and its releases, including `install.sh`, and the hosted service at hidetxt.com.

The model and its known limits are described in [docs/security-model](https://hidetxt.com/docs/security-model/). Those limits are not vulnerabilities by themselves: someone who gets the whole link can read the note, a compromised browser or device sees the text, and whoever runs a server can change the JavaScript it serves.

## Supported versions

Only the latest release gets fixes. Run the installer again to update.
