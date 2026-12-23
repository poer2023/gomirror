#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <windowsx.h>
#include <d3d11.h>
#include <dxgi1_2.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mftransform.h>
#include <codecapi.h>
#include <uiautomation.h>
#include <wrl/client.h>

#include "win_host.h"

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cmath>
#include <cstring>
#include <mutex>
#include <string>
#include <vector>

using Microsoft::WRL::ComPtr;

namespace {

constexpr UINT WM_GM_FRAME     = WM_APP + 1;
constexpr UINT WM_GM_AX_UPDATE = WM_APP + 2;
constexpr UINT WM_GM_TELEMETRY = WM_APP + 3;
constexpr UINT WM_GM_CLOSE     = WM_APP + 4;

static std::wstring utf8ToWide(const std::string& s) {
    if (s.empty()) return L"";
    int needed = MultiByteToWideChar(CP_UTF8, 0, s.data(), (int)s.size(), nullptr, 0);
    if (needed <= 0) return L"";
    std::wstring out(needed, L'\0');
    MultiByteToWideChar(CP_UTF8, 0, s.data(), (int)s.size(), &out[0], needed);
    return out;
}

static std::string wideToUtf8(const wchar_t* ws) {
    if (!ws || !ws[0]) return "";
    int needed = WideCharToMultiByte(CP_UTF8, 0, ws, -1, nullptr, 0, nullptr, nullptr);
    if (needed <= 1) return "";
    std::string out(needed - 1, '\0');
    WideCharToMultiByte(CP_UTF8, 0, ws, -1, &out[0], needed, nullptr, nullptr);
    return out;
}

static CONTROLTYPEID mapUIAControlType(const std::string& role) {
    if (role == "button") return UIA_ButtonControlTypeId;
    if (role == "textfield") return UIA_EditControlTypeId;
    if (role == "statictext") return UIA_TextControlTypeId;
    if (role == "checkbox") return UIA_CheckBoxControlTypeId;
    if (role == "slider") return UIA_SliderControlTypeId;
    if (role == "tab") return UIA_TabItemControlTypeId;
    if (role == "listitem") return UIA_ListItemControlTypeId;
    if (role == "scrollarea") return UIA_PaneControlTypeId;
    if (role == "image") return UIA_ImageControlTypeId;
    if (role == "link") return UIA_HyperlinkControlTypeId;
    return UIA_GroupControlTypeId;
}

struct OwnedAXNode {
    std::string id;
    std::string autoID;
    std::string role;
    std::string label;
    std::string value;
    double normX = 0, normY = 0, normW = 0, normH = 0;
    bool enabled = true;
    bool selected = false;
};

struct WinHostState;
class GMRootProvider;
class GMNodeProvider;

class GMNodeProvider final : public IRawElementProviderSimple,
                             public IRawElementProviderFragment,
                             public IInvokeProvider,
                             public IValueProvider,
                             public IToggleProvider {
public:
    GMNodeProvider(WinHostState* state, GMRootProvider* root, int index, const OwnedAXNode& node);
    ~GMNodeProvider() {
        if (root_) {
            root_->Release();
            root_ = nullptr;
        }
    }

    ULONG STDMETHODCALLTYPE AddRef() override { return InterlockedIncrement(&refCount_); }
    ULONG STDMETHODCALLTYPE Release() override {
        ULONG r = InterlockedDecrement(&refCount_);
        if (r == 0) delete this;
        return r;
    }
    HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override;

    // IRawElementProviderSimple
    HRESULT STDMETHODCALLTYPE get_ProviderOptions(ProviderOptions* pRetVal) override {
        *pRetVal = ProviderOptions_ServerSideProvider | ProviderOptions_UseComThreading;
        return S_OK;
    }
    HRESULT STDMETHODCALLTYPE GetPatternProvider(PATTERNID patternId, IUnknown** pRetVal) override;
    HRESULT STDMETHODCALLTYPE GetPropertyValue(PROPERTYID propertyId, VARIANT* pRetVal) override;
    HRESULT STDMETHODCALLTYPE get_HostRawElementProvider(IRawElementProviderSimple** pRetVal) override {
        *pRetVal = nullptr;
        return S_OK;
    }

    // IRawElementProviderFragment
    HRESULT STDMETHODCALLTYPE Navigate(NavigateDirection direction, IRawElementProviderFragment** pRetVal) override;
    HRESULT STDMETHODCALLTYPE GetRuntimeId(SAFEARRAY** pRetVal) override;
    HRESULT STDMETHODCALLTYPE get_BoundingRectangle(UiaRect* pRetVal) override;
    HRESULT STDMETHODCALLTYPE GetEmbeddedFragmentRoots(SAFEARRAY** pRetVal) override {
        *pRetVal = nullptr;
        return S_OK;
    }
    HRESULT STDMETHODCALLTYPE SetFocus() override { return S_OK; }
    HRESULT STDMETHODCALLTYPE get_FragmentRoot(IRawElementProviderFragmentRoot** pRetVal) override;

    // IInvokeProvider
    HRESULT STDMETHODCALLTYPE Invoke() override;

    // IValueProvider
    HRESULT STDMETHODCALLTYPE SetValue(LPCWSTR val) override;
    HRESULT STDMETHODCALLTYPE get_Value(BSTR* pRetVal) override;
    HRESULT STDMETHODCALLTYPE get_IsReadOnly(BOOL* pRetVal) override {
        *pRetVal = (node_.role == "textfield") ? FALSE : TRUE;
        return S_OK;
    }

    // IToggleProvider
    HRESULT STDMETHODCALLTYPE Toggle() override { return Invoke(); }
    HRESULT STDMETHODCALLTYPE get_ToggleState(ToggleState* pRetVal) override {
        bool checked = (node_.value == "1" || node_.value == "true");
        *pRetVal = checked ? ToggleState_On : ToggleState_Off;
        return S_OK;
    }

    const OwnedAXNode& node() const { return node_; }

private:
    std::atomic<ULONG> refCount_{1};
    WinHostState* state_;
    GMRootProvider* root_;
    int index_;
    OwnedAXNode node_;
};

class GMRootProvider final : public IRawElementProviderSimple,
                             public IRawElementProviderFragment,
                             public IRawElementProviderFragmentRoot {
public:
    explicit GMRootProvider(WinHostState* state) : state_(state) {}
    ~GMRootProvider() = default;

    ULONG STDMETHODCALLTYPE AddRef() override { return InterlockedIncrement(&refCount_); }
    ULONG STDMETHODCALLTYPE Release() override {
        ULONG r = InterlockedDecrement(&refCount_);
        if (r == 0) delete this;
        return r;
    }
    HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override {
        if (!ppv) return E_INVALIDARG;
        if (riid == IID_IUnknown || riid == IID_IRawElementProviderSimple) {
            *ppv = static_cast<IRawElementProviderSimple*>(this);
        } else if (riid == IID_IRawElementProviderFragment) {
            *ppv = static_cast<IRawElementProviderFragment*>(this);
        } else if (riid == IID_IRawElementProviderFragmentRoot) {
            *ppv = static_cast<IRawElementProviderFragmentRoot*>(this);
        } else {
            *ppv = nullptr;
            return E_NOINTERFACE;
        }
        AddRef();
        return S_OK;
    }

    HRESULT STDMETHODCALLTYPE get_ProviderOptions(ProviderOptions* pRetVal) override {
        *pRetVal = ProviderOptions_ServerSideProvider | ProviderOptions_UseComThreading;
        return S_OK;
    }
    HRESULT STDMETHODCALLTYPE GetPatternProvider(PATTERNID, IUnknown** pRetVal) override {
        *pRetVal = nullptr;
        return S_OK;
    }
    HRESULT STDMETHODCALLTYPE GetPropertyValue(PROPERTYID propertyId, VARIANT* pRetVal) override {
        VariantInit(pRetVal);
        if (propertyId == UIA_ControlTypePropertyId) {
            pRetVal->vt = VT_I4;
            pRetVal->lVal = UIA_PaneControlTypeId;
        } else if (propertyId == UIA_NamePropertyId) {
            pRetVal->vt = VT_BSTR;
            pRetVal->bstrVal = SysAllocString(L"iPhone Screen");
        } else if (propertyId == UIA_AutomationIdPropertyId) {
            pRetVal->vt = VT_BSTR;
            pRetVal->bstrVal = SysAllocString(L"gomirror-iphone-screen");
        }
        return S_OK;
    }
    HRESULT STDMETHODCALLTYPE get_HostRawElementProvider(IRawElementProviderSimple** pRetVal) override;

    HRESULT STDMETHODCALLTYPE Navigate(NavigateDirection direction, IRawElementProviderFragment** pRetVal) override;
    HRESULT STDMETHODCALLTYPE GetRuntimeId(SAFEARRAY** pRetVal) override {
        *pRetVal = nullptr;
        return S_OK;
    }
    HRESULT STDMETHODCALLTYPE get_BoundingRectangle(UiaRect* pRetVal) override;
    HRESULT STDMETHODCALLTYPE GetEmbeddedFragmentRoots(SAFEARRAY** pRetVal) override {
        *pRetVal = nullptr;
        return S_OK;
    }
    HRESULT STDMETHODCALLTYPE SetFocus() override { return S_OK; }
    HRESULT STDMETHODCALLTYPE get_FragmentRoot(IRawElementProviderFragmentRoot** pRetVal) override {
        *pRetVal = this;
        AddRef();
        return S_OK;
    }

    HRESULT STDMETHODCALLTYPE ElementProviderFromPoint(double x, double y, IRawElementProviderFragment** pRetVal) override;
    HRESULT STDMETHODCALLTYPE GetFocus(IRawElementProviderFragment** pRetVal) override {
        *pRetVal = nullptr;
        return S_OK;
    }

    GMNodeProvider* getChild(int idx);

private:
    std::atomic<ULONG> refCount_{1};
    WinHostState* state_;
};

struct WinHostState {
    HWND hwnd = nullptr;
    GMWinCallbacksC callbacks{};
    bool activateOnRun = false;
    std::wstring baseTitle = L"GoMirror";

    // D3D11 + DXGI Flip-Model SwapChain (low-latency 1-frame queue)
    ComPtr<ID3D11Device> d3dDevice;
    ComPtr<ID3D11DeviceContext> d3dCtx;
    ComPtr<IDXGISwapChain2> swapChain;
    HANDLE frameWaitable = nullptr;
    ComPtr<ID3D11RenderTargetView> rtv;
    ComPtr<IMFDXGIDeviceManager> dxgiManager;
    ComPtr<IMFTransform> decoder;
    ComPtr<ID3D11VideoDevice> videoDevice;
    ComPtr<ID3D11VideoContext> videoCtx;
    ComPtr<ID3D11VideoProcessorEnumerator> vpEnum;
    ComPtr<ID3D11VideoProcessor> videoProcessor;
    UINT vpWidth = 0;
    UINT vpHeight = 0;
    bool decoderHEVC = false;
    UINT resetToken = 0;

    // Video aspect & pointer state
    double aspectW = 393.0;
    double aspectH = 852.0;
    bool dragging = false;
    POINT dragStart{};
    ULONGLONG dragStartMs = 0;

    // Synchronized AX tree for UIA provider
    std::mutex axMu;
    std::vector<OwnedAXNode> axNodes;
    GMRootProvider* rootProvider = nullptr;

    // Latest-frame queue
    std::mutex frameMu;
    std::vector<uint8_t> pendingFrame;
    bool pendingHEVC = false;
    bool pendingIDR = false;
    uint32_t pendingPTS = 0;
    std::atomic<bool> framePosted{false};
};

static RECT computeVideoRectClient(WinHostState* st) {
    RECT rc{};
    GetClientRect(st->hwnd, &rc);
    int cw = std::max(1L, rc.right - rc.left);
    int ch = std::max(1L, rc.bottom - rc.top);
    double vr = (double)cw / (double)ch;
    double ar = st->aspectW / std::max(1.0, st->aspectH);
    if (vr > ar) {
        int w = (int)(ch * ar);
        int x = (cw - w) / 2;
        return RECT{x, 0, x + w, ch};
    } else {
        int h = (int)(cw / ar);
        int y = (ch - h) / 2;
        return RECT{0, y, cw, y + h};
    }
}

static void clientToNorm(WinHostState* st, int cx, int cy, double& nx, double& ny) {
    RECT vr = computeVideoRectClient(st);
    double w = std::max(1L, vr.right - vr.left);
    double h = std::max(1L, vr.bottom - vr.top);
    nx = std::clamp((cx - vr.left) / w, 0.0, 1.0);
    ny = std::clamp((cy - vr.top) / h, 0.0, 1.0);
}

// --- GMNodeProvider & GMRootProvider implementations ---

GMNodeProvider::GMNodeProvider(WinHostState* state, GMRootProvider* root, int index, const OwnedAXNode& node)
    : state_(state), root_(root), index_(index), node_(node) {
    root_->AddRef();
}

HRESULT STDMETHODCALLTYPE GMNodeProvider::QueryInterface(REFIID riid, void** ppv) {
    if (!ppv) return E_INVALIDARG;
    if (riid == IID_IUnknown || riid == IID_IRawElementProviderSimple) {
        *ppv = static_cast<IRawElementProviderSimple*>(this);
    } else if (riid == IID_IRawElementProviderFragment) {
        *ppv = static_cast<IRawElementProviderFragment*>(this);
    } else if (riid == IID_IInvokeProvider && (node_.role == "button" || node_.role == "tab" || node_.role == "link" || node_.role == "listitem")) {
        *ppv = static_cast<IInvokeProvider*>(this);
    } else if (riid == IID_IValueProvider && (node_.role == "textfield" || node_.role == "statictext")) {
        *ppv = static_cast<IValueProvider*>(this);
    } else if (riid == IID_IToggleProvider && node_.role == "checkbox") {
        *ppv = static_cast<IToggleProvider*>(this);
    } else {
        *ppv = nullptr;
        return E_NOINTERFACE;
    }
    AddRef();
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMNodeProvider::GetPatternProvider(PATTERNID patternId, IUnknown** pRetVal) {
    *pRetVal = nullptr;
    if (patternId == UIA_InvokePatternId && (node_.role == "button" || node_.role == "tab" || node_.role == "link" || node_.role == "listitem")) {
        *pRetVal = static_cast<IInvokeProvider*>(this);
        AddRef();
    } else if (patternId == UIA_ValuePatternId && (node_.role == "textfield" || node_.role == "statictext")) {
        *pRetVal = static_cast<IValueProvider*>(this);
        AddRef();
    } else if (patternId == UIA_TogglePatternId && node_.role == "checkbox") {
        *pRetVal = static_cast<IToggleProvider*>(this);
        AddRef();
    }
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMNodeProvider::GetPropertyValue(PROPERTYID propertyId, VARIANT* pRetVal) {
    VariantInit(pRetVal);
    switch (propertyId) {
        case UIA_ControlTypePropertyId:
            pRetVal->vt = VT_I4;
            pRetVal->lVal = mapUIAControlType(node_.role);
            break;
        case UIA_NamePropertyId:
            pRetVal->vt = VT_BSTR;
            pRetVal->bstrVal = SysAllocString(utf8ToWide(node_.label).c_str());
            break;
        case UIA_AutomationIdPropertyId:
            // Unique AutomationID generated by Go AXStore prevents AMBIGUOUS_TARGET in agent-desktop.
            pRetVal->vt = VT_BSTR;
            pRetVal->bstrVal = SysAllocString(utf8ToWide(node_.autoID).c_str());
            break;
        case UIA_IsEnabledPropertyId:
            pRetVal->vt = VT_BOOL;
            pRetVal->boolVal = node_.enabled ? VARIANT_TRUE : VARIANT_FALSE;
            break;
        case UIA_IsControlElementPropertyId:
        case UIA_IsContentElementPropertyId:
            pRetVal->vt = VT_BOOL;
            pRetVal->boolVal = VARIANT_TRUE;
            break;
        default:
            break;
    }
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMNodeProvider::Navigate(NavigateDirection direction, IRawElementProviderFragment** pRetVal) {
    *pRetVal = nullptr;
    if (direction == NavigateDirection_Parent) {
        *pRetVal = root_;
        root_->AddRef();
        return S_OK;
    }
    if (direction == NavigateDirection_NextSibling) {
        *pRetVal = root_->getChild(index_ + 1);
    } else if (direction == NavigateDirection_PreviousSibling && index_ > 0) {
        *pRetVal = root_->getChild(index_ - 1);
    }
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMNodeProvider::GetRuntimeId(SAFEARRAY** pRetVal) {
    int rId[] = {UiaAppendRuntimeId, index_ + 1};
    SAFEARRAY* psa = SafeArrayCreateVector(VT_I4, 0, 2);
    if (!psa) return E_OUTOFMEMORY;
    for (LONG i = 0; i < 2; ++i) {
        SafeArrayPutElement(psa, &i, &rId[i]);
    }
    *pRetVal = psa;
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMNodeProvider::get_BoundingRectangle(UiaRect* pRetVal) {
    RECT vr = computeVideoRectClient(state_);
    POINT tl{vr.left, vr.top};
    ClientToScreen(state_->hwnd, &tl);
    double w = std::max(1L, vr.right - vr.left);
    double h = std::max(1L, vr.bottom - vr.top);
    pRetVal->left = tl.x + node_.normX * w;
    pRetVal->top = tl.y + node_.normY * h;
    pRetVal->width = std::max(4.0, node_.normW * w);
    pRetVal->height = std::max(4.0, node_.normH * h);
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMNodeProvider::get_FragmentRoot(IRawElementProviderFragmentRoot** pRetVal) {
    *pRetVal = root_;
    root_->AddRef();
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMNodeProvider::Invoke() {
    if (state_->callbacks.on_ax_press) {
        double cx = node_.normX + node_.normW * 0.5;
        double cy = node_.normY + node_.normH * 0.5;
        state_->callbacks.on_ax_press(state_->callbacks.ctx, node_.id.c_str(), cx, cy);
    }
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMNodeProvider::SetValue(LPCWSTR val) {
    if (node_.role != "textfield") return UIA_E_INVALIDOPERATION;
    std::string utf8 = wideToUtf8(val);
    if (state_->callbacks.on_ax_set_value) {
        state_->callbacks.on_ax_set_value(state_->callbacks.ctx, node_.id.c_str(), utf8.c_str());
    }
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMNodeProvider::get_Value(BSTR* pRetVal) {
    *pRetVal = SysAllocString(utf8ToWide(node_.value).c_str());
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMRootProvider::get_HostRawElementProvider(IRawElementProviderSimple** pRetVal) {
    return UiaHostProviderFromHwnd(state_->hwnd, pRetVal);
}

HRESULT STDMETHODCALLTYPE GMRootProvider::Navigate(NavigateDirection direction, IRawElementProviderFragment** pRetVal) {
    *pRetVal = nullptr;
    if (direction == NavigateDirection_FirstChild) {
        *pRetVal = getChild(0);
    } else if (direction == NavigateDirection_LastChild) {
        std::lock_guard<std::mutex> lk(state_->axMu);
        if (!state_->axNodes.empty()) {
            *pRetVal = new GMNodeProvider(state_, this, (int)state_->axNodes.size() - 1, state_->axNodes.back());
        }
    }
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMRootProvider::get_BoundingRectangle(UiaRect* pRetVal) {
    RECT rc{};
    GetWindowRect(state_->hwnd, &rc);
    pRetVal->left = rc.left;
    pRetVal->top = rc.top;
    pRetVal->width = rc.right - rc.left;
    pRetVal->height = rc.bottom - rc.top;
    return S_OK;
}

HRESULT STDMETHODCALLTYPE GMRootProvider::ElementProviderFromPoint(double x, double y, IRawElementProviderFragment** pRetVal) {
    *pRetVal = nullptr;
    POINT pt{(LONG)x, (LONG)y};
    ScreenToClient(state_->hwnd, &pt);
    double nx = 0, ny = 0;
    clientToNorm(state_, pt.x, pt.y, nx, ny);
    std::lock_guard<std::mutex> lk(state_->axMu);
    for (int i = (int)state_->axNodes.size() - 1; i >= 0; --i) {
        const auto& n = state_->axNodes[i];
        if (nx >= n.normX && nx <= n.normX + n.normW && ny >= n.normY && ny <= n.normY + n.normH) {
            *pRetVal = new GMNodeProvider(state_, this, i, n);
            return S_OK;
        }
    }
    *pRetVal = this;
    AddRef();
    return S_OK;
}

GMNodeProvider* GMRootProvider::getChild(int idx) {
    std::lock_guard<std::mutex> lk(state_->axMu);
    if (idx < 0 || idx >= (int)state_->axNodes.size()) return nullptr;
    return new GMNodeProvider(state_, this, idx, state_->axNodes[idx]);
}

// --- D3D11 + MediaFoundation low-latency hardware decode setup ---

static bool initD3D11AndMF(WinHostState* st) {
    UINT flags = D3D11_CREATE_DEVICE_VIDEO_SUPPORT | D3D11_CREATE_DEVICE_BGRA_SUPPORT;
    D3D_FEATURE_LEVEL levels[] = {D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0};
    HRESULT hr = D3D11CreateDevice(
        nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, flags,
        levels, ARRAYSIZE(levels), D3D11_SDK_VERSION,
        &st->d3dDevice, nullptr, &st->d3dCtx);
    if (FAILED(hr)) return false;

    ComPtr<IDXGIDevice> dxgiDev;
    st->d3dDevice.As(&dxgiDev);
    ComPtr<IDXGIAdapter> adapter;
    dxgiDev->GetAdapter(&adapter);
    ComPtr<IDXGIFactory2> factory;
    adapter->GetParent(IID_PPV_ARGS(&factory));

    DXGI_SWAP_CHAIN_DESC1 scd{};
    scd.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
    scd.SampleDesc.Count = 1;
    scd.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
    scd.BufferCount = 2;
    scd.SwapEffect = DXGI_SWAP_EFFECT_FLIP_DISCARD;
    scd.Flags = DXGI_SWAP_CHAIN_FLAG_FRAME_LATENCY_WAITABLE_OBJECT;

    ComPtr<IDXGISwapChain1> sc1;
    hr = factory->CreateSwapChainForHwnd(st->d3dDevice.Get(), st->hwnd, &scd, nullptr, nullptr, &sc1);
    if (FAILED(hr)) return false;
    sc1.As(&st->swapChain);
    if (st->swapChain) {
        st->swapChain->SetMaximumFrameLatency(1);
        st->frameWaitable = st->swapChain->GetFrameLatencyWaitableObject();
    }

    MFStartup(MF_VERSION);
    MFCreateDXGIDeviceManager(&st->resetToken, &st->dxgiManager);
    if (st->dxgiManager) {
        st->dxgiManager->ResetDevice(st->d3dDevice.Get(), st->resetToken);
    }
    return true;
}

static bool ensureMFDecoder(WinHostState* st, bool isHEVC) {
    if (st->decoder && st->decoderHEVC == isHEVC) return true;
    st->decoder.Reset();
    st->decoderHEVC = isHEVC;

    GUID subtype = isHEVC ? MFVideoFormat_HEVC : MFVideoFormat_H264;
    MFT_REGISTER_TYPE_INFO inType{MFMediaType_Video, subtype};
    IMFActivate** activates = nullptr;
    UINT32 count = 0;
    HRESULT hr = MFTEnumEx(MFT_CATEGORY_VIDEO_DECODER, MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SORTANDFILTER, &inType, nullptr, &activates, &count);
    if (FAILED(hr) || count == 0) {
        MFTEnumEx(MFT_CATEGORY_VIDEO_DECODER, MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_ASYNCMFT | MFT_ENUM_FLAG_SORTANDFILTER, &inType, nullptr, &activates, &count);
    }
    if (count == 0 || !activates) return false;

    hr = activates[0]->ActivateObject(IID_PPV_ARGS(&st->decoder));
    for (UINT32 i = 0; i < count; ++i) activates[i]->Release();
    CoTaskMemFree(activates);
    if (FAILED(hr) || !st->decoder) return false;

    if (st->dxgiManager) {
        st->decoder->ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, (ULONG_PTR)st->dxgiManager.Get());
    }
    ComPtr<ICodecAPI> codecApi;
    if (SUCCEEDED(st->decoder.As(&codecApi))) {
        VARIANT v{};
        v.vt = VT_BOOL;
        v.boolVal = VARIANT_TRUE;
        codecApi->SetValue(&CODECAPI_AVLowLatencyMode, &v);
    }

    ComPtr<IMFMediaType> inMT;
    MFCreateMediaType(&inMT);
    inMT->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
    inMT->SetGUID(MF_MT_SUBTYPE, subtype);
    st->decoder->SetInputType(0, inMT.Get(), 0);
    st->decoder->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
    return true;
}

static bool ensureVideoProcessor(WinHostState* st, UINT inW, UINT inH, UINT outW, UINT outH) {
    if (!st->d3dDevice) return false;
    if (!st->videoDevice) {
        st->d3dDevice.As(&st->videoDevice);
        st->d3dCtx.As(&st->videoCtx);
    }
    if (!st->videoDevice || !st->videoCtx) return false;
    if (st->videoProcessor && st->vpWidth == inW && st->vpHeight == inH) return true;

    st->videoProcessor.Reset();
    st->vpEnum.Reset();

    D3D11_VIDEO_PROCESSOR_CONTENT_DESC desc{};
    desc.InputFrameFormat = D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
    desc.InputWidth = inW;
    desc.InputHeight = inH;
    desc.OutputWidth = outW;
    desc.OutputHeight = outH;
    desc.Usage = D3D11_VIDEO_USAGE_PLAYBACK_NORMAL;

    if (FAILED(st->videoDevice->CreateVideoProcessorEnumerator(&desc, &st->vpEnum))) return false;
    if (FAILED(st->videoDevice->CreateVideoProcessor(st->vpEnum.Get(), 0, &st->videoProcessor))) return false;
    st->vpWidth = inW;
    st->vpHeight = inH;
    return true;
}

static void drainAndBlitDecodedOutput(WinHostState* st) {
    if (!st->decoder || !st->swapChain) return;

    MFT_OUTPUT_STREAM_INFO osi{};
    if (FAILED(st->decoder->GetOutputStreamInfo(0, &osi))) return;
    bool providerAlloc = (osi.dwFlags & (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES)) != 0;

    for (;;) {
        MFT_OUTPUT_DATA_BUFFER odb{};
        ComPtr<IMFSample> localSample;
        if (!providerAlloc) {
            MFCreateSample(&localSample);
            ComPtr<IMFMediaBuffer> mb;
            MFCreateMemoryBuffer(std::max<DWORD>(osi.cbSize, 1920 * 1080 * 4), &mb);
            localSample->AddBuffer(mb.Get());
            odb.pSample = localSample.Get();
        }
        DWORD status = 0;
        HRESULT hr = st->decoder->ProcessOutput(0, 1, &odb, &status);
        if (odb.pEvents) {
            odb.pEvents->Release();
            odb.pEvents = nullptr;
        }
        if (hr == MF_E_TRANSFORM_STREAM_CHANGE) {
            ComPtr<IMFMediaType> outMT;
            if (SUCCEEDED(st->decoder->GetOutputAvailableType(0, 0, &outMT))) {
                outMT->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_NV12);
                st->decoder->SetOutputType(0, outMT.Get(), 0);
            }
            if (providerAlloc && odb.pSample) odb.pSample->Release();
            continue;
        }
        if (FAILED(hr) || !odb.pSample) {
            if (providerAlloc && odb.pSample) odb.pSample->Release();
            break;
        }

        ComPtr<IMFMediaBuffer> buf;
        if (SUCCEEDED(odb.pSample->GetBufferByIndex(0, &buf)) && buf) {
            ComPtr<IMFDXGIBuffer> dxgiBuf;
            if (SUCCEEDED(buf.As(&dxgiBuf)) && dxgiBuf) {
                ComPtr<ID3D11Texture2D> srcTex;
                UINT subIdx = 0;
                if (SUCCEEDED(dxgiBuf->GetResource(IID_PPV_ARGS(&srcTex))) && SUCCEEDED(dxgiBuf->GetSubresourceIndex(&subIdx))) {
                    ComPtr<ID3D11Texture2D> backBuffer;
                    if (SUCCEEDED(st->swapChain->GetBuffer(0, IID_PPV_ARGS(&backBuffer)))) {
                        D3D11_TEXTURE2D_DESC sd{}, bd{};
                        srcTex->GetDesc(&sd);
                        backBuffer->GetDesc(&bd);
                        if (ensureVideoProcessor(st, sd.Width, sd.Height, bd.Width, bd.Height)) {
                            D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC ivd{};
                            ivd.ViewDimension = D3D11_VPIV_DIMENSION_TEXTURE2D;
                            ivd.Texture2D.MipSlice = 0;
                            ivd.Texture2D.ArraySlice = subIdx;
                            ComPtr<ID3D11VideoProcessorInputView> inView;
                            ComPtr<ID3D11VideoProcessorOutputView> outView;

                            D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC ovd{};
                            ovd.ViewDimension = D3D11_VPOV_DIMENSION_TEXTURE2D;
                            if (SUCCEEDED(st->videoDevice->CreateVideoProcessorInputView(srcTex.Get(), st->vpEnum.Get(), &ivd, &inView)) &&
                                SUCCEEDED(st->videoDevice->CreateVideoProcessorOutputView(backBuffer.Get(), st->vpEnum.Get(), &ovd, &outView))) {
                                RECT dstRect = computeVideoRectClient(st);
                                st->videoCtx->VideoProcessorSetStreamDestRect(st->videoProcessor.Get(), 0, TRUE, &dstRect);
                                D3D11_VIDEO_PROCESSOR_STREAM stream{};
                                stream.Enable = TRUE;
                                stream.pInputSurface = inView.Get();
                                st->videoCtx->VideoProcessorBlt(st->videoProcessor.Get(), outView.Get(), 0, 1, &stream);
                            }
                        }
                    }
                }
            }
        }
        if (providerAlloc && odb.pSample) {
            odb.pSample->Release();
        }
    }
}

static void renderLatestFrame(WinHostState* st) {
    std::vector<uint8_t> frame;
    bool isHEVC = false;
    uint32_t ptsUs = 0;
    {
        std::lock_guard<std::mutex> lk(st->frameMu);
        frame.swap(st->pendingFrame);
        isHEVC = st->pendingHEVC;
        ptsUs = st->pendingPTS;
        st->framePosted.store(false);
    }
    if (frame.empty() || !st->swapChain) return;

    if (ensureMFDecoder(st, isHEVC)) {
        ComPtr<IMFMediaBuffer> mb;
        if (SUCCEEDED(MFCreateMemoryBuffer((DWORD)frame.size(), &mb))) {
            BYTE* dst = nullptr;
            if (SUCCEEDED(mb->Lock(&dst, nullptr, nullptr))) {
                memcpy(dst, frame.data(), frame.size());
                mb->Unlock();
                mb->SetCurrentLength((DWORD)frame.size());
                ComPtr<IMFSample> sample;
                if (SUCCEEDED(MFCreateSample(&sample))) {
                    sample->AddBuffer(mb.Get());
                    sample->SetSampleTime((LONGLONG)ptsUs * 10); // 100ns units
                    st->decoder->ProcessInput(0, sample.Get(), 0);
                    drainAndBlitDecodedOutput(st);
                }
            }
        }
    }

    if (st->frameWaitable) {
        WaitForSingleObjectEx(st->frameWaitable, 16, TRUE);
    }
    st->swapChain->Present(0, 0);
}

static LRESULT CALLBACK gmWndProc(HWND hwnd, UINT msg, WPARAM wParam, LPARAM lParam) {
    auto* st = reinterpret_cast<WinHostState*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
    switch (msg) {
        case WM_GETOBJECT:
            if (st && (LONG)lParam == UiaRootObjectId && st->rootProvider) {
                return UiaReturnRawElementProvider(hwnd, wParam, lParam, static_cast<IRawElementProviderSimple*>(st->rootProvider));
            }
            break;
        case WM_GM_FRAME:
            if (st) renderLatestFrame(st);
            return 0;
        case WM_GM_AX_UPDATE:
            if (st && st->rootProvider) {
                UiaRaiseAutomationEvent(static_cast<IRawElementProviderSimple*>(st->rootProvider), UIA_LayoutInvalidatedEventId);
            }
            return 0;
        case WM_GM_CLOSE:
            DestroyWindow(hwnd);
            return 0;
        case WM_LBUTTONDOWN:
            if (st) {
                st->dragging = true;
                st->dragStart = POINT{GET_X_LPARAM(lParam), GET_Y_LPARAM(lParam)};
                st->dragStartMs = GetTickCount64();
                SetCapture(hwnd);
            }
            return 0;
        case WM_LBUTTONUP:
            if (st && st->dragging) {
                st->dragging = false;
                ReleaseCapture();
                POINT endPt{GET_X_LPARAM(lParam), GET_Y_LPARAM(lParam)};
                double dist = hypot((double)(endPt.x - st->dragStart.x), (double)(endPt.y - st->dragStart.y));
                double sx, sy, ex, ey;
                clientToNorm(st, st->dragStart.x, st->dragStart.y, sx, sy);
                clientToNorm(st, endPt.x, endPt.y, ex, ey);
                if (dist < 6.0) {
                    if (st->callbacks.on_tap) st->callbacks.on_tap(st->callbacks.ctx, ex, ey);
                } else {
                    int dur = std::max(50, (int)(GetTickCount64() - st->dragStartMs));
                    if (st->callbacks.on_drag) st->callbacks.on_drag(st->callbacks.ctx, sx, sy, ex, ey, dur);
                }
            }
            return 0;
        case WM_MOUSEWHEEL:
            if (st && st->callbacks.on_scroll) {
                POINT pt{GET_X_LPARAM(lParam), GET_Y_LPARAM(lParam)};
                ScreenToClient(hwnd, &pt);
                double nx, ny;
                clientToNorm(st, pt.x, pt.y, nx, ny);
                double dy = (double)GET_WHEEL_DELTA_WPARAM(wParam) / 12.0;
                st->callbacks.on_scroll(st->callbacks.ctx, nx, ny, 0.0, dy);
            }
            return 0;
        case WM_CHAR:
            if (st && st->callbacks.on_key) {
                wchar_t ch = (wchar_t)wParam;
                if (ch == L'\r') {
                    st->callbacks.on_key(st->callbacks.ctx, "", "enter");
                } else if (ch == L'\b') {
                    st->callbacks.on_key(st->callbacks.ctx, "", "backspace");
                } else if (ch >= 32) {
                    wchar_t buf[2] = {ch, 0};
                    std::string u = wideToUtf8(buf);
                    st->callbacks.on_key(st->callbacks.ctx, u.c_str(), "");
                }
            }
            return 0;
        case WM_DESTROY:
            if (st && st->callbacks.on_close) st->callbacks.on_close(st->callbacks.ctx);
            PostQuitMessage(0);
            return 0;
        default:
            break;
    }
    return DefWindowProcW(hwnd, msg, wParam, lParam);
}

} // namespace

void* gm_win_create(const char* title, int width, int height, bool activate_on_run, GMWinCallbacksC cbs) {
    SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);

    auto* st = new WinHostState();
    st->callbacks = cbs;
    st->activateOnRun = activate_on_run;
    st->baseTitle = title ? utf8ToWide(title) : L"GoMirror";

    WNDCLASSEXW wc{};
    wc.cbSize = sizeof(wc);
    wc.lpfnWndProc = gmWndProc;
    wc.hInstance = GetModuleHandleW(nullptr);
    wc.hCursor = LoadCursor(nullptr, IDC_ARROW);
    wc.lpszClassName = L"GoMirrorWindowClass";
    RegisterClassExW(&wc);

    RECT wr{0, 0, width > 0 ? width : 420, height > 0 ? height : 860};
    AdjustWindowRectEx(&wr, WS_OVERLAPPEDWINDOW, FALSE, 0);

    st->hwnd = CreateWindowExW(
        0,
        L"GoMirrorWindowClass",
        st->baseTitle.c_str(),
        WS_OVERLAPPEDWINDOW,
        CW_USEDEFAULT, CW_USEDEFAULT,
        wr.right - wr.left, wr.bottom - wr.top,
        nullptr, nullptr, wc.hInstance, nullptr);

    SetWindowLongPtrW(st->hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(st));
    st->rootProvider = new GMRootProvider(st);
    initD3D11AndMF(st);
    return st;
}

void gm_win_run(void* handle) {
    if (!handle) return;
    auto* st = static_cast<WinHostState*>(handle);
    ShowWindow(st->hwnd, st->activateOnRun ? SW_SHOWNORMAL : SW_SHOWNOACTIVATE);
    UpdateWindow(st->hwnd);

    MSG msg{};
    while (GetMessageW(&msg, nullptr, 0, 0) > 0) {
        TranslateMessage(&msg);
        DispatchMessageW(&msg);
    }
}

void gm_win_submit_frame(void* handle, const uint8_t* data, int len, bool is_hevc, bool is_idr, uint32_t pts_us) {
    if (!handle || !data || len <= 0) return;
    auto* st = static_cast<WinHostState*>(handle);
    {
        std::lock_guard<std::mutex> lk(st->frameMu);
        st->pendingFrame.assign(data, data + len);
        st->pendingHEVC = is_hevc;
        st->pendingIDR = is_idr;
        st->pendingPTS = pts_us;
    }
    if (!st->framePosted.exchange(true)) {
        PostMessageW(st->hwnd, WM_GM_FRAME, 0, 0);
    }
}

void gm_win_update_ax(void* handle, const GMWinAXNodeC* nodes, int count, double screen_w, double screen_h) {
    if (!handle) return;
    auto* st = static_cast<WinHostState*>(handle);
    {
        std::lock_guard<std::mutex> lk(st->axMu);
        if (screen_w > 0 && screen_h > 0) {
            st->aspectW = screen_w;
            st->aspectH = screen_h;
        }
        st->axNodes.clear();
        st->axNodes.reserve(count > 0 ? count : 0);
        for (int i = 0; i < count; ++i) {
            OwnedAXNode n;
            n.id = nodes[i].id ? nodes[i].id : "";
            n.autoID = nodes[i].automation_id ? nodes[i].automation_id : "";
            n.role = nodes[i].role ? nodes[i].role : "group";
            n.label = nodes[i].label ? nodes[i].label : "";
            n.value = nodes[i].value ? nodes[i].value : "";
            n.normX = nodes[i].norm_x;
            n.normY = nodes[i].norm_y;
            n.normW = nodes[i].norm_w;
            n.normH = nodes[i].norm_h;
            n.enabled = nodes[i].enabled;
            n.selected = nodes[i].selected;
            st->axNodes.push_back(std::move(n));
        }
    }
    PostMessageW(st->hwnd, WM_GM_AX_UPDATE, 0, 0);
}

void gm_win_update_telemetry(void* handle, const char* text) {
    if (!handle || !text) return;
    auto* st = static_cast<WinHostState*>(handle);
    std::wstring title = st->baseTitle + L" — " + utf8ToWide(text);
    SetWindowTextW(st->hwnd, title.c_str());
}

void gm_win_close(void* handle) {
    if (!handle) return;
    auto* st = static_cast<WinHostState*>(handle);
    PostMessageW(st->hwnd, WM_GM_CLOSE, 0, 0);
}

void gm_win_destroy(void* handle) {
    if (!handle) return;
    auto* st = static_cast<WinHostState*>(handle);
    if (st->rootProvider) {
        st->rootProvider->Release();
        st->rootProvider = nullptr;
    }
    if (st->frameWaitable) {
        CloseHandle(st->frameWaitable);
        st->frameWaitable = nullptr;
    }
    MFShutdown();
    CoUninitialize();
    delete st;
}
