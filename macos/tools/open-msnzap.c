/* Started when someone keeps Messenger's Dock icon and clicks it later: opens the
 * app around this inner bundle (MSNZap.app/Contents/Helpers/MSNZap.app). */
#include <limits.h>
#include <mach-o/dyld.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

int main(void)
{
    char self[PATH_MAX], app[PATH_MAX], *slash;
    uint32_t size = sizeof(self);
    int i;

    if (_NSGetExecutablePath(self, &size) || !realpath(self, app)) return 1;
    for (i = 0; i < 6; i++) /* open-msnzap, MacOS, Contents, MSNZap.app, Helpers, Contents */
    {
        if (!(slash = strrchr(app, '/'))) return 1;
        *slash = 0;
    }
    execl("/usr/bin/open", "open", app, (char *)NULL);
    return 1;
}
