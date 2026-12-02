class CairnError(Exception):
    """用户能看懂、能自己修的错误（找不到条目、配置写错等）。CLI 打印消息并以退出码 2 结束。"""
