// The C interface of cmd/godwit-ios, as its cgo comment and exports declare it.
// Type-checking reads this copy (Tools/typecheck.sh); a build uses the header Go writes.
#pragma once
#include <stdint.h>
#include <stdlib.h>
typedef void (*godwit_out)(const char *data, int64_t len);
typedef int32_t (*godwit_key_get)(const char *service, const char *user, char **secret);
typedef int32_t (*godwit_key_set)(const char *service, const char *user, const char *secret);
typedef int32_t (*godwit_key_delete)(const char *service, const char *user);
extern char *GodwitStart(char *dataDir, char *language, char *version, godwit_out out, godwit_key_get get, godwit_key_set set, godwit_key_delete del);
extern int32_t GodwitSend(char *data, int64_t n);
extern void GodwitStop(void);
extern void GodwitFree(char *p);
