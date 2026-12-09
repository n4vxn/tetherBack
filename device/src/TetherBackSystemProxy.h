#ifndef TETHERBACK_SYSTEM_PROXY_H
#define TETHERBACK_SYSTEM_PROXY_H

/* Writes/restores State:/Network/Global/Proxies for CFNetwork and apt7-lib.
 * Returns 0 on success. */
int tb_system_proxy_enable(int port, const char *state_dir);
int tb_system_proxy_restore(const char *state_dir);

#endif
