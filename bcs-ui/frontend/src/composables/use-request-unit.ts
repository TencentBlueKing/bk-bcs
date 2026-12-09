import axios from 'axios';
import { onBeforeUnmount, Ref, ref } from 'vue';

/** 透传给 api 层的请求配置 */
export interface IRequestConfig {
  /** 用于中断当前请求的信号 */
  signal?: AbortSignal
  [key: string]: any
}

export interface IRequestUnitOptions<Q, R> {
  /** 实际发起请求的方法，需把 config 透传给 api 层，中断能力才能生效 */
  fetcher: (query: Q, config: IRequestConfig) => Promise<R>
  /** 请求成功且仍是最新一次请求时调用，用于写入业务状态 */
  onSuccess?: (result: R, query: Q) => void
  /** 请求失败（主动取消除外）时调用 */
  onError?: (error: unknown, query: Q) => void
}

export interface IRequestRunOptions {
  /** 静默请求：不切换 loading，用于轮询等后台刷新场景 */
  silent?: boolean
}

export interface IRequestUnit<Q> {
  loading: Ref<boolean>
  /** 发起请求；返回本次结果是否被采纳（被后续请求取代时为 false） */
  run: (query: Q, options?: IRequestRunOptions) => Promise<boolean>
  /** 中断当前在途请求 */
  cancel: () => void
}

/**
 * 请求单元：把「发起请求」收敛为唯一入口
 * 1. 同一时刻只允许一个请求在途，后发请求会中断前一个，避免并发请求互相覆盖；
 * 2. 只有最后一次请求的结果会写入状态，旧响应不会污染数据；
 * 3. loading 与最后一次请求严格绑定，异常与取消都不会让 loading 卡住。
 */
export default function useRequestUnit<Q = Record<string, any>, R = any>({
  fetcher,
  onSuccess,
  onError,
}: IRequestUnitOptions<Q, R>): IRequestUnit<Q> {
  const loading = ref(false);
  // 请求序号：仅最后一次请求的结果/loading 变更会生效
  let seq = 0;
  let controller: AbortController | null = null;

  function cancel() {
    if (!controller) return;
    controller.abort();
    controller = null;
  }

  async function run(query: Q, { silent = false }: IRequestRunOptions = {}) {
    // 中断上一个仍在途的请求，保证同一时刻只有本次请求生效
    cancel();
    seq += 1;
    const current = seq;
    const currentController = new AbortController();
    controller = currentController;
    if (!silent) loading.value = true;

    try {
      const result = await fetcher(query, {
        signal: currentController.signal,
        // 请求生命周期由请求单元管理；交给路由取消会让 promise 悬挂，loading 无法复位
        cancelWhenRouteChange: false,
      });
      if (current !== seq) return false;
      onSuccess?.(result, query);
      return true;
    } catch (error) {
      // 被后续请求中断，或已不是最新请求时，丢弃本次结果
      if (current !== seq || axios.isCancel(error)) return false;
      onError?.(error, query);
      return false;
    } finally {
      if (current === seq) {
        loading.value = false;
        controller = null;
      }
    }
  }

  onBeforeUnmount(cancel);

  return { loading, run, cancel };
}
