/* Test-only functions loaded by a disposable PostgreSQL backend. */
#include "postgres.h"
#include "fmgr.h"
#include "lib/stringinfo.h"
#include "utils/builtins.h"
#include "utils/memutils.h"
#include "utils/waitlab.h"

PG_MODULE_MAGIC;
PG_FUNCTION_INFO_V1(wl_begin);
PG_FUNCTION_INFO_V1(wl_end);

Datum
wl_begin(PG_FUNCTION_ARGS)
{
    static WLState *mem = NULL;
    int target = PG_GETARG_INT32(0);

    if (wl_state)
        elog(ERROR, "waitlab already active");
    if (target < 0)
        elog(ERROR, "invalid target");
    if (!mem)
        mem = MemoryContextAllocZero(TopMemoryContext, sizeof(*mem));
    mem->n = mem->seq = mem->dropped = 0;
    mem->target = target;
    wl_state = mem;
    PG_RETURN_INT32(target);
}

Datum
wl_end(PG_FUNCTION_ARGS)
{
    WLState *st = wl_state;
    StringInfoData buf;
    uint32 i;

    wl_state = NULL; /* format outside the timed interval */
    if (!st)
        elog(ERROR, "waitlab not active");
    if (st->dropped)
        elog(ERROR, "trace overflow: %u records", st->dropped);
    initStringInfo(&buf);
    appendStringInfo(&buf, "%u,%u\n", st->n, st->seq);
    for (i = 0; i < st->n; i++)
    {
        WLRec *r = &st->records[i];

        appendStringInfo(&buf, "%u,%u," UINT64_FORMAT "," UINT64_FORMAT ","
                         UINT64_FORMAT "," UINT64_FORMAT "\n",
                         r->id, r->code, r->lo, r->mark, r->stop, r->hi);
    }
    PG_RETURN_TEXT_P(cstring_to_text_with_len(buf.data, buf.len));
}
