/* setpicture <account> <file>: select the Messenger display picture through
 * Messenger's own automation object, like ownerpicture_windows.go does. */
#define COBJMACROS
#include <windows.h>
#include <ole2.h>
#include <stdio.h>
#include <wchar.h>

static HRESULT get(IDispatch *d, const WCHAR *name, VARIANT *index, VARIANT *out)
{
    DISPID id; DISPPARAMS p = { index, NULL, index ? 1 : 0, 0 };
    HRESULT hr = IDispatch_GetIDsOfNames(d, &IID_NULL, (WCHAR **)&name, 1, LOCALE_USER_DEFAULT, &id);
    VariantInit(out);
    return FAILED(hr) ? hr : IDispatch_Invoke(d, id, &IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_PROPERTYGET, &p, out, NULL, NULL);
}

int wmain(int argc, WCHAR **argv)
{
    const WCHAR *name = L"MyProperty"; DISPID id, put = DISPID_PROPERTYPUT;
    IDispatch *d; CLSID clsid; VARIANT v, a[2]; HRESULT hr; int i;
    if (argc != 3) return 2;
    CoInitialize(NULL);
    if (FAILED(hr = CLSIDFromProgID(L"Messenger.UIAutomation", &clsid)) ||
        FAILED(hr = CoCreateInstance(&clsid, NULL, CLSCTX_ALL, &IID_IDispatch, (void **)&d))) goto fail;
    for (i = 0; ; i++) /* wait for the end of the sign-in */
    {
        hr = get(d, L"MyStatus", NULL, &v);
        if (SUCCEEDED(hr) && V_I4(&v) > 1) break;
        if (i == 60) { printf("not signed in: %08lx\n", hr); return 1; }
        Sleep(250);
    }
    hr = get(d, L"MySigninName", NULL, &v);
    if (FAILED(hr) || V_VT(&v) != VT_BSTR || _wcsicmp(V_BSTR(&v), argv[1])) { printf("other account: %08lx\n", hr); return 1; }
    if (FAILED(hr = IDispatch_GetIDsOfNames(d, &IID_NULL, (WCHAR **)&name, 1, LOCALE_USER_DEFAULT, &id))) goto fail;
    V_VT(&a[1]) = VT_I4; V_I4(&a[1]) = 2;
    V_VT(&a[0]) = VT_BSTR; V_BSTR(&a[0]) = SysAllocString(argv[2]);
    { DISPPARAMS p = { a, &put, 2, 1 };
      if (FAILED(hr = IDispatch_Invoke(d, id, &IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_PROPERTYPUT, &p, NULL, NULL, NULL))) goto fail; }
    hr = get(d, name, &a[1], &v); /* the getter returns Messenger's own copy */
    if (FAILED(hr) || V_VT(&v) != VT_BSTR || !V_BSTR(&v) || !V_BSTR(&v)[0] || !_wcsicmp(V_BSTR(&v), argv[2])) { printf("not selected: %08lx\n", hr); return 1; }
    puts("selected"); return 0;
fail:
    printf("failed: %08lx\n", hr); return 1;
}
