// Minimal CLSID_MenuBand for Wine. Messenger 2009 hosts the shell's menu band
// in its rebar and never shows its main window when the class is missing.
// The band here is an empty window: the classic menu bar stays blank.
#define COBJMACROS
#include <windows.h>
#include <initguid.h>
#include <ole2.h>
#include <ocidl.h>
#include <olectl.h>
#include <docobj.h>
#include <stddef.h>
DEFINE_GUID(CLSID_Band,0x5b4dae26,0xb807,0x11d0,0x98,0x15,0,0xc0,0x4f,0xd9,0x19,0x72);
DEFINE_GUID(I_ShellMenu,0xee1f7637,0xe138,0x11d1,0x83,0x79,0,0xc0,0x4f,0xd9,0x18,0xd0);
DEFINE_GUID(I_DeskBand,0xeb0fe172,0x1a3a,0x11d0,0x89,0xb3,0,0xa0,0xc9,0x0a,0x90,0xac);
DEFINE_GUID(I_DockingWindow,0x012dd920,0x7b26,0x11d0,0x8c,0xa9,0,0xa0,0xc9,0x2d,0xbf,0xe8);
DEFINE_GUID(I_MenuBand,0x568804cd,0xcbd7,0x11d0,0x98,0x16,0,0xc0,0x4f,0xd9,0x19,0x72);
DEFINE_GUID(I_WinEventHandler,0xea5f2d61,0xe008,0x11cf,0x99,0xcb,0,0xc0,0x4f,0xd6,0x44,0x97);
typedef struct { const void *shell,*desk,*menu,*evt,*site,*cmd; LONG ref; HWND wnd; IUnknown *owner; HMENU hmenu; HWND howner; DWORD mflags;
  IUnknown *cb; UINT id,anc; DWORD flags; } Band;
#define FROM(p,f) ((Band*)((char*)(p)-offsetof(Band,f)))
static HRESULT qi(Band*b,REFIID i,void**o){
  if(!o) return E_POINTER;
  if(IsEqualGUID(i,&IID_IUnknown)||IsEqualGUID(i,&I_ShellMenu)) *o=&b->shell;
  else if(IsEqualGUID(i,&I_DeskBand)||IsEqualGUID(i,&I_DockingWindow)||IsEqualGUID(i,&IID_IOleWindow)) *o=&b->desk;
  else if(IsEqualGUID(i,&I_MenuBand)) *o=&b->menu;
  else if(IsEqualGUID(i,&I_WinEventHandler)) *o=&b->evt;
  else if(IsEqualGUID(i,&IID_IObjectWithSite)) *o=&b->site;
  else if(IsEqualGUID(i,&IID_IOleCommandTarget)) *o=&b->cmd;
  else { *o=NULL; return E_NOINTERFACE; }
  InterlockedIncrement(&b->ref); return S_OK; }
static ULONG rel(Band*b){ LONG r=InterlockedDecrement(&b->ref); if(!r){ if(b->wnd)DestroyWindow(b->wnd); if(b->owner)IUnknown_Release(b->owner); if(b->cb)IUnknown_Release(b->cb); HeapFree(GetProcessHeap(),0,b);} return r; }
#define UNK(f) static HRESULT WINAPI f##_qi(void*p,REFIID i,void**o){return qi(FROM(p,f),i,o);} \
  static ULONG WINAPI f##_add(void*p){return InterlockedIncrement(&FROM(p,f)->ref);} static ULONG WINAPI f##_rel(void*p){return rel(FROM(p,f));}
UNK(shell) UNK(desk) UNK(menu) UNK(evt) UNK(site) UNK(cmd)
static HRESULT WINAPI sInit(void*p,IUnknown*cb,UINT id,UINT anc,DWORD fl){Band*b=FROM(p,shell); if(cb)IUnknown_AddRef(cb); if(b->cb)IUnknown_Release(b->cb); b->cb=cb;b->id=id;b->anc=anc;b->flags=fl;return S_OK;}
static HRESULT WINAPI sInfo(void*p,IUnknown**cb,UINT*id,UINT*anc,DWORD*fl){Band*b=FROM(p,shell); if(cb){*cb=b->cb;if(b->cb)IUnknown_AddRef(b->cb);} if(id)*id=b->id; if(anc)*anc=b->anc; if(fl)*fl=b->flags; return S_OK;}
static HRESULT WINAPI sSetF(void*p,void*f,void*pidl,HKEY k,DWORD fl){return S_OK;}
static HRESULT WINAPI sGetF(void*p,DWORD*fl,void**pidl,REFIID i,void**o){if(o)*o=NULL;return E_NOTIMPL;}
static HRESULT WINAPI sSetM(void*p,HMENU m,HWND w,DWORD fl){Band*b=FROM(p,shell);b->hmenu=m;b->howner=w;b->mflags=fl;return S_OK;}
static HRESULT WINAPI sGetM(void*p,HMENU*m,HWND*w,DWORD*fl){Band*b=FROM(p,shell);if(m)*m=b->hmenu;if(w)*w=b->howner;if(fl)*fl=b->mflags;return S_OK;}
static HRESULT WINAPI sInval(void*p,void*d,DWORD fl){return S_OK;}
static HRESULT WINAPI sState(void*p,void*d){return E_NOTIMPL;}
static HRESULT WINAPI sTool(void*p,IUnknown*u,DWORD fl){return S_OK;}
static HRESULT WINAPI dWnd(void*p,HWND*w){Band*b=FROM(p,desk); if(!w)return E_POINTER;
  if(!b->wnd){ HWND par=NULL; IOleWindow*ow; if(b->owner&&SUCCEEDED(IUnknown_QueryInterface(b->owner,&IID_IOleWindow,(void**)&ow))){IOleWindow_GetWindow(ow,&par);IOleWindow_Release(ow);}
    b->wnd=CreateWindowExW(0,L"Static",L"",par?WS_CHILD:WS_POPUP,0,0,0,0,par,NULL,GetModuleHandleW(NULL),NULL);} 
  *w=b->wnd; return b->wnd?S_OK:E_FAIL;}
static HRESULT WINAPI dHelp(void*p,BOOL e){return E_NOTIMPL;}
static HRESULT WINAPI dShow(void*p,BOOL s){Band*b=FROM(p,desk); if(b->wnd)ShowWindow(b->wnd,s?SW_SHOW:SW_HIDE); return S_OK;}
static HRESULT WINAPI dClose(void*p,DWORD r){return dShow(p,FALSE);}
static HRESULT WINAPI dResize(void*p,const RECT*r,IUnknown*u,BOOL f){return E_NOTIMPL;}
// DESKBANDINFO: dwMask, ptMinSize, ptMaxSize, ptIntegral, ptActual, title[256], modeflags, bkgnd
static HRESULT WINAPI dInfo(void*p,DWORD id,DWORD view,DWORD*i){ if(!i)return E_POINTER; for(int k=1;k<9;k++)i[k]=0; i[5]=i[6]=1; return S_OK;}
static HRESULT WINAPI mIs(void*p,MSG*m){return S_FALSE;}
static HRESULT WINAPI mTr(void*p,MSG*m,LRESULT*r){return S_FALSE;}
static HRESULT WINAPI eOn(void*p,HWND h,UINT m,WPARAM w,LPARAM l,LRESULT*r){return S_FALSE;}
static HRESULT WINAPI eOwn(void*p,HWND h){return h&&FROM(p,evt)->wnd==h?S_OK:S_FALSE;}
static HRESULT WINAPI wSet(void*p,IUnknown*u){Band*b=FROM(p,site); if(u)IUnknown_AddRef(u); if(b->owner)IUnknown_Release(b->owner); b->owner=u; return S_OK;}
static HRESULT WINAPI wGet(void*p,REFIID i,void**o){Band*b=FROM(p,site); if(b->owner)return IUnknown_QueryInterface(b->owner,i,o); *o=NULL; return E_FAIL;}
static HRESULT WINAPI cQ(void*p,const GUID*g,ULONG n,OLECMD*c,OLECMDTEXT*t){return OLECMDERR_E_UNKNOWNGROUP;}
static HRESULT WINAPI cE(void*p,const GUID*g,DWORD id,DWORD o,VARIANT*i,VARIANT*r){return S_OK;}
static const void *vS[]={shell_qi,shell_add,shell_rel,sInit,sInfo,sSetF,sGetF,sSetM,sGetM,sInval,sState,sTool};
static const void *vD[]={desk_qi,desk_add,desk_rel,dWnd,dHelp,dShow,dClose,dResize,dInfo};
static const void *vM[]={menu_qi,menu_add,menu_rel,mIs,mTr};
static const void *vE[]={evt_qi,evt_add,evt_rel,eOn,eOwn};
static const void *vW[]={site_qi,site_add,site_rel,wSet,wGet};
static const void *vC[]={cmd_qi,cmd_add,cmd_rel,cQ,cE};
static HRESULT WINAPI fQi(void*p,REFIID i,void**o){ if(IsEqualGUID(i,&IID_IUnknown)||IsEqualGUID(i,&IID_IClassFactory)){*o=p;return S_OK;} *o=NULL; return E_NOINTERFACE;}
static ULONG WINAPI fRef(void*p){return 2;}
static HRESULT WINAPI fNew(void*p,IUnknown*u,REFIID i,void**o){ if(u)return CLASS_E_NOAGGREGATION; Band*b=HeapAlloc(GetProcessHeap(),HEAP_ZERO_MEMORY,sizeof*b); if(!b)return E_OUTOFMEMORY;
  b->shell=vS;b->desk=vD;b->menu=vM;b->evt=vE;b->site=vW;b->cmd=vC;b->ref=1; HRESULT r=qi(b,i,o); rel(b); return r;}
static HRESULT WINAPI fLock(void*p,BOOL l){return S_OK;}
static const void *vF[]={fQi,fRef,fRef,fNew,fLock}; static const void *factory=vF;
HRESULT WINAPI DllGetClassObject(REFCLSID c,REFIID i,void**o){ if(!IsEqualGUID(c,&CLSID_Band))return CLASS_E_CLASSNOTAVAILABLE; return fQi(&factory,i,o);}
HRESULT WINAPI DllCanUnloadNow(void){return S_FALSE;}
