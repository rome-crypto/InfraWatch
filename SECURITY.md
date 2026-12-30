# Security

Run this version on a trusted Linux lab host. Only explicit loopback IP addresses are accepted for the API listener and monitored target. Use port forwarding only inside a trusted lab. Local processes on that host can access metrics and incident status. The API rejects non-loopback HTTP Host values.

The probe sends one request at a time to the configured path, with a bounded timeout. It ignores proxies, declines redirects and accepts no credentials, query strings or fragments in the target URL. It never runs remediation commands. Configure the target for a service you own or are authorized to monitor.

Report suspected vulnerabilities privately to the repository maintainer with the affected commit, expected behavior and observed result. Keep sensitive host details out of public issues.
