/* play <file>: DirectShow, then PlaySound for wav; reports each step */
#define COBJMACROS
#include <windows.h>
#include <dshow.h>
#include <stdio.h>
int wmain(int c, WCHAR **v) { IGraphBuilder *g; IMediaControl *m; IMediaEvent *e; IMediaPosition *p; HRESULT h; long code = 0; REFTIME d = 0;
  CoInitialize(0); h = CoCreateInstance(&CLSID_FilterGraph, 0, CLSCTX_INPROC_SERVER, &IID_IGraphBuilder, (void **)&g); printf("graph %08lx\n", h); if (h) return 1;
  h = IGraphBuilder_RenderFile(g, v[1], 0); printf("render %08lx\n", h);
  IGraphBuilder_QueryInterface(g, &IID_IMediaControl, (void **)&m); IGraphBuilder_QueryInterface(g, &IID_IMediaEvent, (void **)&e); IGraphBuilder_QueryInterface(g, &IID_IMediaPosition, (void **)&p);
  IMediaPosition_get_Duration(p, &d); printf("duration %.2f\n", d); h = IMediaControl_Run(m); printf("run %08lx\n", h); h = IMediaEvent_WaitForCompletion(e, 6000, &code); printf("complete %08lx code %ld\n", h, code); return 0; }
