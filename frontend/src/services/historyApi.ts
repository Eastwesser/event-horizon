import api from './api';

export interface HistoryEvent {
  id: string;
  user_id: string;
  event_type: string;
  payload_json: string;
  created_at_unix: number;
}

export const historyApi = {
  list: async (
    limit = 10,
    offset = 0,
    eventType = '',
  ): Promise<{ events: HistoryEvent[]; total: number }> => {
    const { data } = await api.get('/history', {
      params: {
        limit,
        offset,
        ...(eventType ? { event_type: eventType } : {}),
      },
    });
    return {
      events: data.events ?? [],
      total: data.total ?? 0,
    };
  },

  /** Admin-only: inspect any user's event trail as JSON (RBAC on gateway). */
  adminList: async (
    userId: string,
    limit = 10,
    offset = 0,
    eventType = '',
  ): Promise<{ user_id: string; events: HistoryEvent[]; total: number }> => {
    const { data } = await api.get('/admin/history', {
      params: {
        user_id: userId,
        limit,
        offset,
        ...(eventType ? { event_type: eventType } : {}),
      },
    });
    return {
      user_id: data.user_id ?? userId,
      events: data.events ?? [],
      total: data.total ?? 0,
    };
  },
};
