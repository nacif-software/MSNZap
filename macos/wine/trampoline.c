/* Wine always starts new processes through lib/wine/x86_64-unix/wine, and macOS
 * would name them after that file. This stand-in continues as Wine's real loader,
 * which the app keeps in the inner bundle Contents/Helpers/MSNZap.app, so they show
 * up as MSNZap. The loader finds ntdll.so, which is next to this file, by argv[0]. */
#include <limits.h>
#include <mach-o/dyld.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#define LOADER "/../../../../../Helpers/MSNZap.app/Contents/MacOS/MSNZap"

int main(int argc, char **argv)
{
    char self[PATH_MAX], wine[PATH_MAX], dir[PATH_MAX], path[PATH_MAX + sizeof(LOADER)], loader[PATH_MAX], *slash;
    uint32_t size = sizeof(self);

    if (!_NSGetExecutablePath(self, &size) && realpath(self, wine))
    {
        strcpy(dir, wine);
        if ((slash = strrchr(dir, '/'))) *slash = 0;
        argv[0] = wine;
        snprintf(path, sizeof(path), "%s" LOADER, dir);
        if (realpath(path, loader)) execv(loader, argv);
    }
    perror("MSNZap: cannot start the Wine loader");
    return 1;
}
